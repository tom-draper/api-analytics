package analytics

import (
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/tom-draper/api-analytics/analytics/go/core"
)

type Config struct {
	PrivacyLevel int
	ServerURL    string
	GetPath      func(c *fiber.Ctx) string
	GetHostname  func(c *fiber.Ctx) string
	GetUserAgent func(c *fiber.Ctx) string
	GetIPAddress func(c *fiber.Ctx) string
	GetUserID    func(c *fiber.Ctx) string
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

func Analytics(apiKey string) func(c *fiber.Ctx) error {
	return AnalyticsWithConfig(apiKey, NewConfig())
}

func AnalyticsWithConfig(apiKey string, config *Config) func(c *fiber.Ctx) error {
	middleware, _ := AnalyticsWithClient(apiKey, config)
	return middleware
}

// AnalyticsWithClient is like AnalyticsWithConfig but also returns the underlying
// client. Call client.Shutdown() on graceful exit to flush buffered requests: the
// client batches and flushes roughly once a minute, so the final batch is lost on
// exit otherwise. The client is nil when apiKey is empty; Shutdown handles that.
func AnalyticsWithClient(apiKey string, config *Config) (func(c *fiber.Ctx) error, *core.Client) {
	client := core.NewClient(apiKey, "Fiber", config.PrivacyLevel, config.ServerURL)
	middleware := func(c *fiber.Ctx) error {
		start := time.Now()
		// Stays true if a handler panics, so the deferred log records the 500 that
		// recover middleware registered earlier will respond with.
		panicked := true
		defer func() {
			status := c.Response().StatusCode()
			if panicked {
				status = fiber.StatusInternalServerError
			}

			// Fiber strings point into the request buffer, which is reused once this
			// handler returns. The data is buffered until the next flush, so every
			// string must be copied or it is overwritten by later requests.
			client.LogRequest(core.RequestData{
				Hostname:     strings.Clone(getHostname(c, config)),
				Path:         strings.Clone(getPath(c, config)),
				IPAddress:    strings.Clone(getIPAddress(c, config)),
				UserAgent:    strings.Clone(getUserAgent(c, config)),
				Method:       strings.Clone(c.Method()),
				Status:       status,
				ResponseTime: time.Since(start).Milliseconds(),
				UserID:       strings.Clone(getUserID(c, config)),
				CreatedAt:    start.Format(time.RFC3339),
			})
		}()

		// Fiber only turns a returned error into a response after every middleware
		// has finished, so run the error handler here (as Fiber's own logger does)
		// to record the status that is really sent.
		if err := c.Next(); err != nil {
			if err := c.App().ErrorHandler(c, err); err != nil {
				_ = c.SendStatus(fiber.StatusInternalServerError)
			}
		}
		panicked = false
		return nil
	}
	return middleware, client
}

func getHostname(c *fiber.Ctx, config *Config) string {
	if config.GetHostname != nil {
		return config.GetHostname(c)
	}
	return GetHostname(c)
}

func getPath(c *fiber.Ctx, config *Config) string {
	if config.GetPath != nil {
		return config.GetPath(c)
	}
	return GetPath(c)
}

func getUserAgent(c *fiber.Ctx, config *Config) string {
	if config.GetUserAgent != nil {
		return config.GetUserAgent(c)
	}
	return GetUserAgent(c)
}

func getIPAddress(c *fiber.Ctx, config *Config) string {
	if config.PrivacyLevel >= 2 {
		return ""
	}

	if config.GetIPAddress != nil {
		return config.GetIPAddress(c)
	}
	return GetIPAddress(c)
}

func getUserID(c *fiber.Ctx, config *Config) string {
	if config.GetUserID != nil {
		return config.GetUserID(c)
	}
	return GetUserID(c)
}

func GetHostname(c *fiber.Ctx) string {
	return c.Hostname()
}

func GetPath(c *fiber.Ctx) string {
	return c.Path()
}

func GetUserAgent(c *fiber.Ctx) string {
	return string(c.Request().Header.UserAgent())
}

func GetIPAddress(c *fiber.Ctx) string {
	if ip := c.Get("CF-Connecting-IP"); ip != "" {
		return ip
	}
	if fwd := c.Get("X-Forwarded-For"); fwd != "" {
		return strings.TrimSpace(strings.SplitN(fwd, ",", 2)[0])
	}
	if ip := c.Get("X-Real-IP"); ip != "" {
		return ip
	}
	return c.IP()
}

func GetUserID(c *fiber.Ctx) string {
	return ""
}
