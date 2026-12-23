package analytics

import (
	"net/http"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/tom-draper/api-analytics/analytics/go/core"
)

type Config struct {
	PrivacyLevel int
	ServerURL    string
	GetPath      func(c echo.Context) string
	GetHostname  func(c echo.Context) string
	GetUserAgent func(c echo.Context) string
	GetIPAddress func(c echo.Context) string
	GetUserID    func(c echo.Context) string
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

func Analytics(apiKey string) echo.MiddlewareFunc {
	return AnalyticsWithConfig(apiKey, NewConfig())
}

func AnalyticsWithConfig(apiKey string, config *Config) echo.MiddlewareFunc {
	middleware, _ := AnalyticsWithClient(apiKey, config)
	return middleware
}

// AnalyticsWithClient is like AnalyticsWithConfig but also returns the underlying
// client. Call client.Shutdown() on graceful exit to flush buffered requests: the
// client batches and flushes roughly once a minute, so the final batch is lost on
// exit otherwise. The client is nil when apiKey is empty; Shutdown handles that.
func AnalyticsWithClient(apiKey string, config *Config) (echo.MiddlewareFunc, *core.Client) {
	client := core.NewClient(apiKey, "Echo", config.PrivacyLevel, config.ServerURL)
	middleware := func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			start := time.Now()
			// Stays true if a handler panics, so the deferred log records the 500
			// that recover middleware registered earlier will respond with.
			panicked := true
			defer func() {
				status := c.Response().Status
				if panicked {
					status = http.StatusInternalServerError
				}

				client.LogRequest(core.RequestData{
					Hostname:     getHostname(c, config),
					IPAddress:    getIPAddress(c, config),
					Path:         getPath(c, config),
					UserAgent:    getUserAgent(c, config),
					Method:       c.Request().Method,
					Status:       status,
					ResponseTime: time.Since(start).Milliseconds(),
					UserID:       getUserID(c, config),
					CreatedAt:    start.Format(time.RFC3339),
				})
			}()

			err := next(c)
			if err != nil {
				// Echo only turns a returned error into a response after every
				// middleware has finished, so run the error handler here to record
				// the status that is really sent. The response is then committed, so
				// returning the error to outer middleware does not send it twice.
				c.Error(err)
			}
			panicked = false
			return err
		}
	}
	return middleware, client
}

func getHostname(c echo.Context, config *Config) string {
	if config.GetHostname != nil {
		return config.GetHostname(c)
	}
	return GetHostname(c)
}

func getPath(c echo.Context, config *Config) string {
	if config.GetPath != nil {
		return config.GetPath(c)
	}
	return GetPath(c)
}

func getUserAgent(c echo.Context, config *Config) string {
	if config.GetUserAgent != nil {
		return config.GetUserAgent(c)
	}
	return GetUserAgent(c)
}

func getIPAddress(c echo.Context, config *Config) string {
	// IP address never sent to the server for privacy level 2 and above
	if config.PrivacyLevel >= 2 {
		return ""
	}

	if config.GetIPAddress != nil {
		return config.GetIPAddress(c)
	}
	return GetIPAddress(c)
}

func getUserID(c echo.Context, config *Config) string {
	if config.GetUserID != nil {
		return config.GetUserID(c)
	}
	return GetUserID(c)
}

func GetHostname(c echo.Context) string {
	return c.Request().Host
}

func GetPath(c echo.Context) string {
	return c.Request().URL.Path
}

func GetUserAgent(c echo.Context) string {
	return c.Request().UserAgent()
}

func GetIPAddress(c echo.Context) string {
	return c.RealIP()
}

func GetUserID(c echo.Context) string {
	return ""
}
