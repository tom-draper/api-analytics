package database

import (
	"net"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	locationRegex = regexp.MustCompile(`^[A-Z]{2}$`)
	// UUID shape: 8-4-4-4-12 lowercase hex characters. This checks the layout
	// only, not the version or variant nibbles, so it accepts any UUID-shaped
	// string, not strictly v4.
	uuidRegex = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// Maximum accepted lengths for stored string fields. These match the
// character varying(255) columns in the requests and user_agents tables (see
// server/self-hosting/database/schema.sql): a longer value cannot be stored,
// so the logger truncates to these lengths before validation.
const (
	MaxPathLength      = 255
	MaxHostnameLength  = 255
	MaxUserAgentLength = 255
	MaxUserIDLength    = 255
	MaxReferrerLength  = 255
)

func ValidDate(date time.Time) bool {
	if date.IsZero() {
		return false
	}

	// Check if date is within reasonable bounds (not too far in past/future)
	now := time.Now()
	minDate := now.AddDate(-100, 0, 0) // 100 years ago
	maxDate := now.AddDate(10, 0, 0)   // 10 years in future

	return date.After(minDate) && date.Before(maxDate)
}

// ValidString reports whether a value is safe to store as Postgres text.
//
// Logged values are request data (paths, user agents, referrers), so content
// that merely looks like SQL is legitimate and accepted: every query in this
// package is parameterized, and the logger inserts via COPY, so a value is
// never parsed as SQL. This checks only what Postgres itself cannot store:
// null bytes, control characters, and invalid UTF-8, any of which would abort
// the enclosing batch insert.
func ValidString(value string) bool {
	if value == "" {
		return false
	}

	if len(value) > 10000 {
		return false
	}

	if !utf8.ValidString(value) {
		return false
	}

	for _, r := range value {
		if r == 0 || (unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r') {
			return false
		}
	}

	return true
}

func ValidHostname(hostname string) bool {
	if hostname == "" || len(hostname) > MaxHostnameLength {
		return false
	}

	if !ValidString(hostname) {
		return false
	}

	return true
}

func ValidPath(path string) bool {
	if path == "" {
		return false
	}

	if len(path) > MaxPathLength {
		return false
	}

	if !ValidString(path) {
		return false
	}

	return true
}

func ValidUserAgent(userAgent string) bool {
	if userAgent == "" {
		return false
	}

	if len(userAgent) > MaxUserAgentLength {
		return false
	}

	if !ValidString(userAgent) {
		return false
	}

	return true
}

func ValidUserID(userID string) bool {
	if userID == "" {
		return false
	}

	if len(userID) < 1 || len(userID) > MaxUserIDLength {
		return false
	}

	if !ValidString(userID) {
		return false
	}

	return true
}

func ValidLocation(location string) bool {
	if len(location) != 2 {
		return false
	}

	// Must be uppercase letters only
	return locationRegex.MatchString(location)
}

func ValidStatus(status int) bool {
	return status >= 100 && status <= 599
}

func ValidIPAddress(ipAddress string) bool {
	if ipAddress == "" {
		return false
	}

	if len(ipAddress) > 45 { // Max IPv6 length
		return false
	}

	ip := net.ParseIP(ipAddress)
	return ip != nil
}

// reservedRanges are blocks that aren't publicly routable, or that can lead to
// an address that isn't, and that the net.IP methods don't cover.
var reservedRanges = parseCIDRs(
	"0.0.0.0/8",       // this network
	"100.64.0.0/10",   // carrier-grade NAT
	"192.0.0.0/24",    // IETF protocol assignments
	"192.0.2.0/24",    // documentation
	"192.88.99.0/24",  // 6to4 relay
	"198.18.0.0/15",   // benchmarking
	"198.51.100.0/24", // documentation
	"203.0.113.0/24",  // documentation
	"240.0.0.0/4",     // reserved, including broadcast
	"::/96",           // IPv4-compatible
	"64:ff9b:1::/48",  // local-use NAT64
	"100::/64",        // discard
	"2001::/32",       // Teredo, embeds an IPv4 address
	"2001:db8::/32",   // documentation
	"2002::/16",       // 6to4, embeds an IPv4 address
	"fec0::/10",       // site-local
)

// nat64Range maps the whole of IPv4, so its addresses are as public as the IPv4
// address they end with. Hosts with only IPv6 reach IPv4 sites through it.
var nat64Range = parseCIDRs("64:ff9b::/96")[0]

func parseCIDRs(cidrs ...string) []*net.IPNet {
	ranges := make([]*net.IPNet, len(cidrs))
	for i, cidr := range cidrs {
		_, ipNet, err := net.ParseCIDR(cidr)
		if err != nil {
			panic(err)
		}
		ranges[i] = ipNet
	}
	return ranges
}

// IsPublicIP reports whether ip is a globally routable public address. It
// returns false for loopback, unspecified, link-local (including the
// 169.254.169.254 cloud metadata endpoint), private (RFC 1918 and IPv6 ULA),
// multicast and other reserved addresses. It is the single source of truth
// for SSRF address filtering, used both to validate monitor URLs on submission
// and to guard the monitor pinger's outbound dialer.
func IsPublicIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsInterfaceLocalMulticast() ||
		ip.IsPrivate() {
		return false
	}
	if nat64Range.Contains(ip) {
		return IsPublicIP(ip[12:16])
	}
	for _, reserved := range reservedRanges {
		if reserved.Contains(ip) {
			return false
		}
	}
	return true
}

// ValidAPIKey reports whether a string has UUID shape (used for API keys and
// user IDs). It gates format only; it does not check the UUID version.
func ValidAPIKey(apiKey string) bool {
	if apiKey == "" {
		return false
	}

	// Must be exactly 36 characters (UUID format with hyphens)
	if len(apiKey) != 36 {
		return false
	}

	// Convert to lowercase for validation
	apiKey = strings.ToLower(apiKey)

	// Match UUID shape (layout only, not version/variant)
	return uuidRegex.MatchString(apiKey)
}
