package analytics

import (
	"bufio"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/tom-draper/api-analytics/analytics/go/core"
)

// http.ResponseWriter wrapper to store status code
type responseWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func createResponseWriter(w http.ResponseWriter) *responseWriter {
	// net/http sends a 200 when the handler never writes a header.
	return &responseWriter{ResponseWriter: w, status: http.StatusOK}
}

func (rw *responseWriter) WriteHeader(code int) {
	if rw.wroteHeader {
		return
	}

	// Informational headers may be followed by more headers; 101 is final.
	if code >= 100 && code < 200 && code != http.StatusSwitchingProtocols {
		rw.ResponseWriter.WriteHeader(code)
		return
	}

	rw.status = code
	rw.ResponseWriter.WriteHeader(code)
	rw.wroteHeader = true
}

// Unwrap gives http.ResponseController access to the underlying writer.
func (rw *responseWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

// Flush keeps streaming handlers, which look for an http.Flusher, working.
func (rw *responseWriter) Flush() {
	if !rw.wroteHeader {
		rw.WriteHeader(http.StatusOK)
	}
	_ = http.NewResponseController(rw.ResponseWriter).Flush()
}

// Hijack keeps connection upgrades, such as WebSockets, working.
func (rw *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, buf, err := http.NewResponseController(rw.ResponseWriter).Hijack()
	if err == nil {
		rw.status = http.StatusSwitchingProtocols
		rw.wroteHeader = true
	}
	return conn, buf, err
}

func (rw *responseWriter) Write(b []byte) (int, error) {
	if !rw.wroteHeader {
		rw.WriteHeader(http.StatusOK)
	}
	return rw.ResponseWriter.Write(b)
}

type Config struct {
	PrivacyLevel int
	ServerURL    string
	GetPath      func(r *http.Request) string
	GetHostname  func(r *http.Request) string
	GetUserAgent func(r *http.Request) string
	GetIPAddress func(r *http.Request) string
	GetUserID    func(r *http.Request) string
}

func NewConfig() *Config {
	return &Config{
		PrivacyLevel: 0,
		ServerURL:    core.DefaultServerURL,
		GetPath:      GetPath,
		GetHostname:  GetHostname,
		GetUserAgent: GetUserAgent,
		GetIPAddress: GetIPAddress,
		GetUserID:    GetUserID,
	}
}

func Analytics(apiKey string) func(next http.Handler) http.Handler {
	return AnalyticsWithConfig(apiKey, NewConfig())
}

func AnalyticsWithConfig(apiKey string, config *Config) func(next http.Handler) http.Handler {
	middleware, _ := AnalyticsWithClient(apiKey, config)
	return middleware
}

// AnalyticsWithClient is like AnalyticsWithConfig but also returns the underlying
// client. Call client.Shutdown() on graceful exit to flush buffered requests: the
// client batches and flushes roughly once a minute, so the final batch is lost on
// exit otherwise. The client is nil when apiKey is empty; Shutdown handles that.
func AnalyticsWithClient(apiKey string, config *Config) (func(next http.Handler) http.Handler, *core.Client) {
	client := core.NewClient(apiKey, "Chi", config.PrivacyLevel, config.ServerURL)
	middleware := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rw := createResponseWriter(w) // Wrap to store status code
			start := time.Now()
			// Stays true if a handler panics. The panic is left to propagate, so
			// recoverer middleware registered earlier can report and answer it.
			panicked := true
			defer func() {
				status := rw.status
				if panicked && !rw.wroteHeader {
					status = http.StatusInternalServerError
				}

				client.LogRequest(core.RequestData{
					Hostname:     getHostname(r, config),
					IPAddress:    getIPAddress(r, config),
					Path:         getPath(r, config),
					UserAgent:    getUserAgent(r, config),
					Method:       r.Method,
					Status:       status,
					ResponseTime: time.Since(start).Milliseconds(),
					UserID:       getUserID(r, config),
					CreatedAt:    start.Format(time.RFC3339),
				})
			}()

			next.ServeHTTP(rw, r)
			panicked = false
		})
	}
	return middleware, client
}

func getHostname(r *http.Request, config *Config) string {
	if config.GetHostname != nil {
		return config.GetHostname(r)
	}
	return GetHostname(r)
}

func getPath(r *http.Request, config *Config) string {
	if config.GetPath != nil {
		return config.GetPath(r)
	}
	return GetPath(r)
}

func getUserAgent(r *http.Request, config *Config) string {
	if config.GetUserAgent != nil {
		return config.GetUserAgent(r)
	}
	return GetUserAgent(r)
}

func getIPAddress(r *http.Request, config *Config) string {
	// IP address never sent to the server for privacy level 2 and above
	if config.PrivacyLevel >= 2 {
		return ""
	}

	if config.GetIPAddress != nil {
		return config.GetIPAddress(r)
	}
	return GetIPAddress(r)
}

func getUserID(r *http.Request, config *Config) string {
	if config.GetUserID != nil {
		return config.GetUserID(r)
	}
	return GetUserID(r)
}

func GetHostname(r *http.Request) string {
	return r.Host
}

func GetPath(r *http.Request) string {
	return r.URL.Path
}

func GetUserAgent(r *http.Request) string {
	return r.UserAgent()
}

func GetIPAddress(r *http.Request) string {
	if ip := r.Header.Get("CF-Connecting-IP"); ip != "" {
		return ip
	}
	if fwd := r.Header.Get("X-Forwarded-For"); fwd != "" {
		return strings.TrimSpace(strings.SplitN(fwd, ",", 2)[0])
	}
	if ip := r.Header.Get("X-Real-IP"); ip != "" {
		return ip
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	return ip
}

func GetUserID(r *http.Request) string {
	return ""
}
