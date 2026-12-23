package routes

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/oschwald/geoip2-golang"
	"github.com/tom-draper/api-analytics/server/database"
	"github.com/tom-draper/api-analytics/server/logger/internal/log"
	"github.com/tom-draper/api-analytics/server/logger/internal/ratelimit"
)

const (
	P1 PrivacyLevel = iota
	P2
	P3
)

type PrivacyLevel int

// ipUsage describes how a request's client IP may be used under a given privacy
// level. The enum is offset from the documented level by one (P1 = level 0).
type ipUsage struct {
	store         bool // persist the IP address
	inferLocation bool // read the IP to infer a country
	hash          bool // include the IP in the user hash
}

// ipUsageForPrivacy maps a privacy level to how the client IP may be used. See
// the "Client ID and Privacy" section of the README:
//
//	P1 (level 0): infer location, then store the IP.
//	P2 (level 1): infer location, then discard the IP.
//	P3 (level 2): never access the IP; never infer location.
//
// Levels at or above P3 (including out-of-range values) get the most private
// treatment; anything at or below P1 is treated as level 0.
func ipUsageForPrivacy(level PrivacyLevel) ipUsage {
	switch {
	case level >= P3:
		return ipUsage{}
	case level == P2:
		return ipUsage{inferLocation: true, hash: true}
	default:
		return ipUsage{store: true, inferLocation: true, hash: true}
	}
}

type RequestData struct {
	Path         string `json:"path"`
	Hostname     string `json:"hostname"`
	IPAddress    string `json:"ip_address"`
	UserAgent    string `json:"user_agent"`
	Method       string `json:"method"`
	Status       int    `json:"status"`
	Referrer     string `json:"referrer"`
	ResponseTime int    `json:"response_time"`
	UserID       string `json:"user_id"`
	CreatedAt    string `json:"created_at"`
}

type Payload struct {
	APIKey       string        `json:"api_key"`
	Requests     []RequestData `json:"requests"`
	Framework    string        `json:"framework"`
	PrivacyLevel PrivacyLevel  `json:"privacy_level"`
}

type ProcessedRequest struct {
	Path         string
	Hostname     *string // nil when the client sent none
	IPAddress    *string
	UserHash     string
	Referrer     string
	Status       int16
	ResponseTime int16
	Method       int16
	Framework    int16
	Location     string
	UserID       string
	UserAgent    string
	CreatedAt    time.Time
	UserAgentID  *int // nil when the client sent no user agent
}

const frameworkOther int16 = 255

// maxResponseTime is the largest response time the smallint response_time column
// can hold. A payload is decoded before per-request validation, so an oversized
// value is clamped here rather than dropped, and a value that overflowed int16
// (the previous field type) can no longer fail the whole batch's JSON binding.
const maxResponseTime = 32767

// applyUserAgentIDs sets each request's UserAgentID from ids, returning the
// requests that resolved and a count of those dropped. A request with no user
// agent is kept with a NULL user_agent_id.
//
// A request whose user agent did not resolve would carry user_agent_id 0, which
// no user_agents row has, so the foreign key would reject the COPY and lose the
// entire batch. Dropping only the affected requests keeps the rest insertable.
func applyUserAgentIDs(requests []ProcessedRequest, ids map[string]int) ([]ProcessedRequest, int) {
	resolved := requests[:0]
	for _, request := range requests {
		if request.UserAgent == "" {
			request.UserAgentID = nil
			resolved = append(resolved, request)
			continue
		}
		id, exists := ids[request.UserAgent]
		if !exists {
			continue
		}
		request.UserAgentID = &id
		resolved = append(resolved, request)
	}
	return resolved, len(requests) - len(resolved)
}

// truncate shortens a value to at most n bytes without splitting a multi-byte
// character. Slicing raw bytes could cut a rune in half and leave invalid
// UTF-8, which Postgres rejects, failing the whole batch insert.
func truncate(value string, n int) string {
	if len(value) <= n {
		return value
	}
	for n > 0 && !utf8.RuneStart(value[n]) {
		n--
	}
	return value[:n]
}

var methodID = map[string]int16{
	"GET": 0, "POST": 1, "PUT": 2, "PATCH": 3, "DELETE": 4,
	"OPTIONS": 5, "CONNECT": 6, "HEAD": 7, "TRACE": 8,
}

var frameworkID = map[string]int16{
	"FastAPI": 0, "Flask": 1, "Gin": 2, "Echo": 3, "Express": 4,
	"Fastify": 5, "Koa": 6, "Chi": 7, "Fiber": 8, "Actix": 9,
	"Axum": 10, "Tornado": 11, "Django": 12, "Rails": 13, "Laravel": 14,
	"Sinatra": 15, "Rocket": 16, "ASP.NET Core": 17, "Hono": 18,
}

func logRequestHandler(db *database.DB, geoIPDB *geoip2.Reader, cache *Cache, rateLimit int, maxInsert int, hashSecret string) gin.HandlerFunc {
	rateLimiter := ratelimit.NewRateLimiter(rateLimit)

	return func(c *gin.Context) {
		var payload Payload
		if err := c.ShouldBindJSON(&payload); err != nil {
			status := http.StatusBadRequest
			msg := fmt.Sprintf("Invalid request data: %s", err.Error())
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				status = http.StatusRequestEntityTooLarge
				msg = fmt.Sprintf("Request body too large. Maximum %d bytes.", tooLarge.Limit)
			}
			log.LogClientError(c.ClientIP(), "", msg)
			c.JSON(status, gin.H{"status": status, "message": msg})
			return
		}

		// Clean up API key (users sometimes provide it in quotes),
		// and normalise case so that case variants of one key share a rate-limit
		// bucket rather than each getting their own.
		payload.APIKey = strings.ToLower(strings.TrimSpace(strings.ReplaceAll(payload.APIKey, "\"", "")))

		if payload.APIKey == "" {
			msg := "API key required."
			log.LogClientError(c.ClientIP(), "", msg)
			c.JSON(http.StatusBadRequest, gin.H{"status": http.StatusBadRequest, "message": msg})
			return
		}

		if !database.ValidAPIKey(payload.APIKey) {
			msg := "Invalid API key format. Expected UUID format."
			log.LogClientError(c.ClientIP(), payload.APIKey, msg)
			c.JSON(http.StatusBadRequest, gin.H{"status": http.StatusBadRequest, "message": msg})
			return
		}

		// Rate limit before the existence lookup so a flood on a single key is
		// throttled without repeatedly hitting the database.
		if rateLimiter.RateLimited(payload.APIKey) {
			msg := "Too many requests."
			log.LogClientError(c.ClientIP(), payload.APIKey, msg)
			c.JSON(http.StatusTooManyRequests, gin.H{"status": http.StatusTooManyRequests, "message": msg})
			return
		}

		ctx := c.Request.Context()

		var exists bool
		if err := db.Pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE api_key = $1)", payload.APIKey).Scan(&exists); err != nil {
			log.Error(fmt.Sprintf("key=%s: failed to verify API key: %v", payload.APIKey, err))
			c.JSON(http.StatusInternalServerError, gin.H{"status": http.StatusInternalServerError, "message": "Database error."})
			return
		}
		if !exists {
			msg := "API key not found."
			log.LogClientError(c.ClientIP(), payload.APIKey, msg)
			c.JSON(http.StatusUnauthorized, gin.H{"status": http.StatusUnauthorized, "message": msg})
			return
		}

		if len(payload.Requests) == 0 {
			msg := "Payload contains no logged requests."
			log.LogClientError(c.ClientIP(), payload.APIKey, msg)
			c.JSON(http.StatusBadRequest, gin.H{"status": http.StatusBadRequest, "message": msg})
			return
		}

		framework, ok := frameworkID[payload.Framework]
		if !ok {
			framework = frameworkOther
		}

		validRequests := make([]ProcessedRequest, 0, len(payload.Requests))
		userAgents := make([]string, 0, len(payload.Requests))
		uniqueUserAgents := make(map[string]struct{})

		// Privacy level is fixed for the whole payload, so resolve IP usage once.
		usage := ipUsageForPrivacy(payload.PrivacyLevel)

		truncated := false
		for _, request := range payload.Requests {
			if len(validRequests) >= maxInsert {
				// Cap reached with requests still unprocessed; report it so the
				// client can tell the batch was not fully logged.
				truncated = true
				break
			}

			method, ok := methodID[request.Method]
			if !ok {
				continue
			}

			// A missing user agent (common from scripts and health checkers) is
			// stored as a NULL user_agent_id rather than dropping the request.
			request.UserAgent = truncate(request.UserAgent, database.MaxUserAgentLength)
			if request.UserAgent != "" && !database.ValidUserAgent(request.UserAgent) {
				continue
			}

			request.UserID = truncate(request.UserID, database.MaxUserIDLength)
			if request.UserID != "" && !database.ValidUserID(request.UserID) {
				continue
			}

			// A missing hostname (e.g. an HTTP/1.0 request with no Host header) is
			// stored as NULL rather than dropping the request.
			var hostname *string
			request.Hostname = truncate(request.Hostname, database.MaxHostnameLength)
			if request.Hostname != "" {
				if !database.ValidHostname(request.Hostname) {
					continue
				}
				hostname = &request.Hostname
			}

			request.Path = truncate(request.Path, database.MaxPathLength)
			if !database.ValidPath(request.Path) {
				continue
			}

			request.Referrer = truncate(request.Referrer, database.MaxReferrerLength)
			if request.Referrer != "" && !database.ValidString(request.Referrer) {
				continue
			}

			if request.ResponseTime < 0 {
				continue
			}
			// Clamp to the smallint column ceiling so a genuinely slow request is
			// still recorded (saturated) rather than dropped or overflowing.
			if request.ResponseTime > maxResponseTime {
				request.ResponseTime = maxResponseTime
			}

			if !database.ValidStatus(request.Status) {
				continue
			}

			var ipAddress *string
			// Only persist the IP when the privacy level allows it AND it parses as
			// a real address. The ip_address column is a Postgres cidr, so a single
			// unparseable value (e.g. an "X-Forwarded-For" list, a hostname, or an
			// ip:port) would abort the whole COPY and drop every request in the
			// batch. Storing NULL for a bad IP keeps the rest of the batch valid.
			if usage.store && database.ValidIPAddress(request.IPAddress) {
				ipAddress = &request.IPAddress
			}

			var location string
			if usage.inferLocation {
				location = getCountryCode(geoIPDB, cache, request.IPAddress)
			}

			hashIP := request.IPAddress
			if !usage.hash {
				hashIP = ""
			}
			userHash := getUserHash(hashSecret, hashIP, request.UserAgent)

			// Fall back to now when the timestamp is missing, unparseable, or wildly
			// out of range (e.g. a misconfigured client clock), so a bad value can't
			// skew time-series analytics with a far-past or far-future row.
			createdAt, err := time.Parse(time.RFC3339Nano, request.CreatedAt)
			if err != nil || !database.ValidDate(createdAt) {
				createdAt = time.Now().UTC()
			}

			if _, seen := uniqueUserAgents[request.UserAgent]; !seen && request.UserAgent != "" {
				uniqueUserAgents[request.UserAgent] = struct{}{}
				userAgents = append(userAgents, request.UserAgent)
			}

			validRequests = append(validRequests, ProcessedRequest{
				Path:         request.Path,
				Hostname:     hostname,
				IPAddress:    ipAddress,
				UserHash:     userHash,
				Referrer:     request.Referrer,
				Status:       int16(request.Status),
				ResponseTime: int16(request.ResponseTime),
				Method:       method,
				Framework:    framework,
				Location:     location,
				UserID:       request.UserID,
				UserAgent:    request.UserAgent,
				CreatedAt:    createdAt,
			})
		}

		if len(validRequests) == 0 {
			log.Info(fmt.Sprintf("key=%s: no valid requests to insert (received %d)", payload.APIKey, len(payload.Requests)))
			c.JSON(http.StatusBadRequest, gin.H{"status": http.StatusBadRequest, "message": "Invalid request data."})
			return
		}

		userAgentIDs, err := ensureUserAgentIDs(ctx, db, cache, userAgents)
		if err != nil {
			log.Error(fmt.Sprintf("key=%s: failed to ensure user agent IDs: %v", payload.APIKey, err))
			c.JSON(http.StatusInternalServerError, gin.H{"status": http.StatusInternalServerError, "message": "Database error."})
			return
		}

		validRequests, unresolved := applyUserAgentIDs(validRequests, userAgentIDs)
		if unresolved > 0 {
			log.Error(fmt.Sprintf("key=%s: dropped %d requests with unresolved user agents", payload.APIKey, unresolved))
		}

		if len(validRequests) == 0 {
			log.Error(fmt.Sprintf("key=%s: no user agents could be resolved (received %d)", payload.APIKey, len(payload.Requests)))
			c.JSON(http.StatusInternalServerError, gin.H{"status": http.StatusInternalServerError, "message": "Database error."})
			return
		}

		_, err = db.Pool.CopyFrom(
			ctx,
			pgx.Identifier{"requests"},
			[]string{
				"api_key", "path", "hostname", "ip_address", "user_hash",
				"referrer", "status", "response_time", "method", "framework",
				"location", "user_id", "created_at", "user_agent_id",
			},
			pgx.CopyFromSlice(len(validRequests), func(i int) ([]any, error) {
				req := validRequests[i]
				return []any{
					payload.APIKey, req.Path, req.Hostname, req.IPAddress, req.UserHash,
					req.Referrer, req.Status, req.ResponseTime, req.Method, req.Framework,
					req.Location, req.UserID, req.CreatedAt, req.UserAgentID,
				}, nil
			}),
		)

		if err != nil {
			log.Error(fmt.Sprintf(
				"copy failed: api_key=%s request_count=%d error=%v",
				payload.APIKey, len(validRequests), err,
			))
			if pgErr, ok := err.(*pgconn.PgError); ok {
				log.Error(fmt.Sprintf(
					"postgres error: code=%s message=%s detail=%s hint=%s",
					pgErr.Code, pgErr.Message, pgErr.Detail, pgErr.Hint,
				))
			}
			c.JSON(http.StatusInternalServerError, gin.H{
				"status":  http.StatusInternalServerError,
				"message": "Database insert failed.",
			})
			return
		}

		resp := gin.H{
			"status":   http.StatusCreated,
			"message":  "API requests logged successfully.",
			"logged":   len(validRequests),
			"received": len(payload.Requests),
		}
		if truncated {
			// Data that was accepted is still stored (201), but tell the client the
			// batch exceeded the server limit so it does not assume all was logged.
			resp["truncated"] = true
			resp["message"] = fmt.Sprintf("Batch exceeded the server limit of %d requests; only the first %d were logged.", maxInsert, len(validRequests))
		}
		c.JSON(http.StatusCreated, resp)
		log.LogRequestsInserted(payload.APIKey, len(validRequests), len(payload.Requests))
	}
}
