package routes

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/tom-draper/api-analytics/server/api/internal/config"
	"github.com/tom-draper/api-analytics/server/database"
)

// A single page requested through ?page=N used to always report has_more: false.
func TestGetRequestsHandlerHasMore(t *testing.T) {
	url := os.Getenv("POSTGRES_URL")
	if url == "" {
		t.Skip("POSTGRES_URL not set")
	}
	ctx := context.Background()
	db, err := database.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	const key = "5b1d7c52-2f0c-4b9e-8a55-0c6f5d1f7a02"
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	cleanup := func() {
		exec("DELETE FROM requests WHERE api_key = $1;", key)
		exec("DELETE FROM users WHERE api_key = $1;", key)
	}
	cleanup()
	defer cleanup()

	exec("INSERT INTO users (api_key, user_id, created_at) VALUES ($1, $2, NOW());", key, testUserID)
	exec(`INSERT INTO requests (api_key, method, created_at, path, status, response_time, framework)
		SELECT $1, 0, NOW(), '/', 200, 1, 0 FROM generate_series(1, 3);`, key)

	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		page string
		rows int
		more bool
	}{{"1", 2, true}, {"2", 1, false}, {"0", 3, false}} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodGet, "/requests/"+testUserID+"?page="+tc.page, nil)
		c.Params = gin.Params{{Key: "userID", Value: testUserID}}
		getRequestsHandler(db, &config.Config{PageSize: 2, MaxLoad: 100})(c)

		reader, err := gzip.NewReader(recorder.Body)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Requests []any `json:"requests"`
			HasMore  bool  `json:"has_more"`
		}
		if err := json.NewDecoder(reader).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if len(body.Requests) != tc.rows || body.HasMore != tc.more {
			t.Errorf("page %s: %d rows, has_more %v; want %d, %v", tc.page, len(body.Requests), body.HasMore, tc.rows, tc.more)
		}
	}
}
