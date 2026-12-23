package analytics

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tom-draper/api-analytics/analytics/go/core"
)

type Config struct {
	PrivacyLevel int
	ServerURL    string
	GetPath      func(c *gin.Context) string
	GetHostname  func(c *gin.Context) string
	GetUserAgent func(c *gin.Context) string
	GetIPAddress func(c *gin.Context) string
	GetUserID    func(c *gin.Context) string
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

func Analytics(apiKey string) gin.HandlerFunc {
	return AnalyticsWithConfig(apiKey, NewConfig())
}

func AnalyticsWithConfig(apiKey string, config *Config) gin.HandlerFunc {
	middleware, _ := AnalyticsWithClient(apiKey, config)
	return middleware
}

// AnalyticsWithClient is like AnalyticsWithConfig but also returns the underlying
// client. Call client.Shutdown() on graceful exit to flush buffered requests: the
// client batches and flushes roughly once a minute, so the final batch is lost on
// exit otherwise. The client is nil when apiKey is empty; Shutdown handles that.
func AnalyticsWithClient(apiKey string, config *Config) (gin.HandlerFunc, *core.Client) {
	client := core.NewClient(apiKey, "Gin", config.PrivacyLevel, config.ServerURL)
	middleware := func(c *gin.Context) {
		start := time.Now()
		// Stays true if a handler panics, so the deferred log records the 500 that
		// recovery middleware registered earlier will respond with.
		panicked := true
		defer func() {
			status := c.Writer.Status()
			if panicked {
				status = http.StatusInternalServerError
			}

			client.LogRequest(core.RequestData{
				Hostname:     getHostname(c, config),
				IPAddress:    getIPAddress(c, config),
				Path:         getPath(c, config),
				UserAgent:    getUserAgent(c, config),
				Method:       c.Request.Method,
				Status:       status,
				ResponseTime: time.Since(start).Milliseconds(),
				UserID:       getUserID(c, config),
				CreatedAt:    start.Format(time.RFC3339),
			})
		}()

		c.Next()
		panicked = false
	}
	return middleware, client
}

func getHostname(c *gin.Context, config *Config) string {
	if config.GetHostname != nil {
		return config.GetHostname(c)
	}
	return c.Request.Host
}

func getPath(c *gin.Context, config *Config) string {
	if config.GetPath != nil {
		return config.GetPath(c)
	}
	return GetPath(c)
}

func getUserAgent(c *gin.Context, config *Config) string {
	if config.GetUserAgent != nil {
		return config.GetUserAgent(c)
	}
	return GetUserAgent(c)
}

func getIPAddress(c *gin.Context, config *Config) string {
	// IP address never sent to the server for privacy level 2 and above
	if config.PrivacyLevel >= 2 {
		return ""
	}

	if config.GetIPAddress != nil {
		return config.GetIPAddress(c)
	}
	return GetIPAddress(c)
}

func getUserID(c *gin.Context, config *Config) string {
	if config.GetUserID != nil {
		return config.GetUserID(c)
	}
	return GetUserID(c)
}

func GetHostname(c *gin.Context) string {
	return c.Request.Host
}

func GetPath(c *gin.Context) string {
	return c.Request.URL.Path
}

func GetUserAgent(c *gin.Context) string {
	return c.Request.UserAgent()
}

func GetIPAddress(c *gin.Context) string {
	return c.ClientIP()
}

func GetUserID(c *gin.Context) string {
	return ""
}
