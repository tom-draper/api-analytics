package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/tom-draper/api-analytics/server/api/internal/config"
)

// requestsRecorderFor drives getRequestsHandler far enough to see how the page
// query is handled. The handler rejects a bad page before touching the
// database, so a nil DB is only reached if validation wrongly lets it through,
// which would panic and fail the test loudly.
func requestsRecorderFor(t *testing.T, rawQuery string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/requests/"+testUserID+"?"+rawQuery, nil)
	c.Params = gin.Params{{Key: "userID", Value: testUserID}}

	getRequestsHandler(nil, &config.Config{PageSize: 250_000, MaxLoad: 1_000_000})(c)
	return recorder
}

// An unparseable page must not reach the database. strconv.Atoi returns 0 on
// failure and page 0 means "load every page", so falling through would turn a
// typo into the most expensive query the endpoint can run.
func TestGetRequestsHandlerRejectsUnparseablePage(t *testing.T) {
	for _, rawQuery := range []string{
		"page=abc",
		"page=1.5",
		"page=",
		"page=%20",
		"page=one",
		"page=1e3",
		"page=0x10",
		"page=" + strings.Repeat("9", 40), // overflows int
	} {
		t.Run(rawQuery, func(t *testing.T) {
			// An empty value is treated as absent, so it keeps the default page.
			if rawQuery == "page=" {
				t.Skip("empty page is absent, covered by TestGetRequestsHandlerAbsentPage")
			}

			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("%s reached the database instead of being rejected: %v", rawQuery, r)
				}
			}()

			recorder := requestsRecorderFor(t, rawQuery)
			if recorder.Code != http.StatusBadRequest {
				t.Errorf("status = %d, expected %d for %s", recorder.Code, http.StatusBadRequest, rawQuery)
			}
			if !strings.Contains(recorder.Body.String(), "Invalid page number") {
				t.Errorf("body = %q, expected an invalid page message", recorder.Body.String())
			}
		})
	}
}

// A negative page becomes a negative OFFSET, which Postgres rejects with an
// error, surfacing as a 500. It must be refused before reaching the database.
func TestGetRequestsHandlerRejectsNegativePage(t *testing.T) {
	for _, rawQuery := range []string{"page=-1", "page=-5", "page=-250000"} {
		t.Run(rawQuery, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("%s reached the database instead of being rejected: %v", rawQuery, r)
				}
			}()

			recorder := requestsRecorderFor(t, rawQuery)
			if recorder.Code != http.StatusBadRequest {
				t.Errorf("status = %d, expected %d for %s", recorder.Code, http.StatusBadRequest, rawQuery)
			}
		})
	}
}

// A valid page must still be accepted and reach the database layer. Page 0 is
// the load-every-page sentinel and stays valid on this route.
func TestGetRequestsHandlerAcceptsValidPage(t *testing.T) {
	for _, rawQuery := range []string{"page=1", "page=3", "page=0"} {
		t.Run(rawQuery, func(t *testing.T) {
			defer func() {
				// Reaching the nil DB proves the page passed validation.
				_ = recover()
			}()

			recorder := requestsRecorderFor(t, rawQuery)
			if recorder.Code == http.StatusBadRequest {
				t.Errorf("%s was rejected, expected it to be accepted", rawQuery)
			}
		})
	}
}

func TestGetRequestsHandlerAbsentPage(t *testing.T) {
	defer func() {
		_ = recover()
	}()

	recorder := requestsRecorderFor(t, "")
	if recorder.Code == http.StatusBadRequest {
		t.Error("an absent page was rejected, expected it to default to page 1")
	}
}

// paginatedRecorderFor drives getPaginatedRequestsHandler with a :page param.
func paginatedRecorderFor(t *testing.T, page string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/requests/"+testUserID+"/"+page, nil)
	c.Params = gin.Params{
		{Key: "userID", Value: testUserID},
		{Key: "page", Value: page},
	}

	getPaginatedRequestsHandler(nil, &config.Config{PageSize: 250_000, MaxLoad: 1_000_000})(c)
	return recorder
}

// Unlike the query route, this one is strictly 1-based: page 0 is not a
// sentinel and was already rejected, but negatives were not.
func TestGetPaginatedRequestsHandlerRejectsPagesBelowOne(t *testing.T) {
	for _, page := range []string{"0", "-1", "-5", "abc"} {
		t.Run("page="+page, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("page %s reached the database instead of being rejected: %v", page, r)
				}
			}()

			recorder := paginatedRecorderFor(t, page)
			if recorder.Code != http.StatusBadRequest {
				t.Errorf("status = %d, expected %d for page %s", recorder.Code, http.StatusBadRequest, page)
			}
		})
	}
}

func TestGetPaginatedRequestsHandlerAcceptsValidPage(t *testing.T) {
	for _, page := range []string{"1", "2", "100"} {
		t.Run("page="+page, func(t *testing.T) {
			defer func() {
				// Reaching the nil DB proves the page passed validation.
				_ = recover()
			}()

			recorder := paginatedRecorderFor(t, page)
			if recorder.Code == http.StatusBadRequest {
				t.Errorf("page %s was rejected, expected it to be accepted", page)
			}
		})
	}
}

const testUserID = "3f2b8c1e-9a4d-4e6f-8b2a-1c5d7e9f0a3b"

// users.user_id is a uuid column, so a malformed ID must be rejected before the
// query rather than surfacing as a Postgres cast error and a 500.
func TestRequestsHandlersRejectMalformedUserID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{PageSize: 250_000, MaxLoad: 1_000_000}
	for _, userID := range []string{"", "some-user-id", "3f2b8c1e9a4d4e6f8b2a1c5d7e9f0a3b", testUserID + "x"} {
		t.Run(userID, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("user ID %q reached the database: %v", userID, r)
				}
			}()
			for _, handler := range []gin.HandlerFunc{getRequestsHandler(nil, cfg), getPaginatedRequestsHandler(nil, cfg)} {
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodGet, "/requests/x/1", nil)
				c.Params = gin.Params{{Key: "userID", Value: userID}, {Key: "page", Value: "1"}}
				handler(c)
				if recorder.Code != http.StatusBadRequest {
					t.Errorf("status = %d, expected %d", recorder.Code, http.StatusBadRequest)
				}
			}
		})
	}
}
