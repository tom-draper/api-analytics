package routes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func queriesFor(t *testing.T, rawQuery string) DataFetchQueries {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/data?"+rawQuery, nil)
	return getQueriesFromRequest(c)
}

func TestGetQueriesFromRequestUserIDSpellings(t *testing.T) {
	// The documented name is userId; userID was the only spelling the handler
	// used to accept. An unmatched name silently drops the filter and returns
	// unfiltered data, so every reasonable spelling must resolve.
	for _, rawQuery := range []string{
		"userId=abc",
		"userID=abc",
		"user_id=abc",
		"userid=abc",
		"USERID=abc",
		"User_Id=abc",
	} {
		t.Run(rawQuery, func(t *testing.T) {
			if got := queriesFor(t, rawQuery).userID; got != "abc" {
				t.Errorf("userID = %q, expected %q", got, "abc")
			}
		})
	}
}

func TestGetQueriesFromRequestIPAddressSpellings(t *testing.T) {
	for _, rawQuery := range []string{
		"ipAddress=1.2.3.4",
		"ip_address=1.2.3.4",
		"ipaddress=1.2.3.4",
		"IPAddress=1.2.3.4",
		"ip=1.2.3.4",
	} {
		t.Run(rawQuery, func(t *testing.T) {
			if got := queriesFor(t, rawQuery).ipAddress; got != "1.2.3.4" {
				t.Errorf("ipAddress = %q, expected %q", got, "1.2.3.4")
			}
		})
	}
}

func TestGetQueriesFromRequestDateRangeSpellings(t *testing.T) {
	for _, rawQuery := range []string{
		"dateFrom=2022-01-01",
		"date_from=2022-01-01",
		"datefrom=2022-01-01",
	} {
		t.Run(rawQuery, func(t *testing.T) {
			got := queriesFor(t, rawQuery).dateFrom
			if got.IsZero() || got.Format("2006-01-02") != "2022-01-01" {
				t.Errorf("dateFrom = %v, expected 2022-01-01", got)
			}
		})
	}
}

func TestGetQueriesFromRequestDocumentedExample(t *testing.T) {
	// The example from the README's data API section.
	queries := queriesFor(t, "page=3&dateFrom=2022-01-01&hostname=apianalytics.dev&status=200&userId=b56cbd92-1168-4d7b-8d94-0418da207908")

	if queries.page != 3 {
		t.Errorf("page = %d, expected 3", queries.page)
	}
	if queries.hostname != "apianalytics.dev" {
		t.Errorf("hostname = %q, expected %q", queries.hostname, "apianalytics.dev")
	}
	if queries.status != 200 {
		t.Errorf("status = %d, expected 200", queries.status)
	}
	if queries.userID != "b56cbd92-1168-4d7b-8d94-0418da207908" {
		t.Errorf("userID = %q, expected the documented user ID", queries.userID)
	}
	if queries.dateFrom.Format("2006-01-02") != "2022-01-01" {
		t.Errorf("dateFrom = %v, expected 2022-01-01", queries.dateFrom)
	}
}

func TestGetQueriesFromRequestUnsetFiltersAreEmpty(t *testing.T) {
	queries := queriesFor(t, "")

	if queries.page != 1 {
		t.Errorf("page = %d, expected the default of 1", queries.page)
	}
	if queries.userID != "" || queries.ipAddress != "" || queries.hostname != "" || queries.location != "" {
		t.Errorf("expected no filters to be set, got %+v", queries)
	}
	if queries.status != 0 {
		t.Errorf("status = %d, expected 0", queries.status)
	}
	if queries.compact {
		t.Error("compact = true, expected false")
	}
}

func TestGetQueriesFromRequestConflictingSpellingsAreDeterministic(t *testing.T) {
	// Two spellings of one filter must always resolve to the same value rather
	// than depending on map iteration order.
	first := queriesFor(t, "user_id=aaa&userId=zzz").userID
	for range 50 {
		if got := queriesFor(t, "user_id=aaa&userId=zzz").userID; got != first {
			t.Fatalf("userID resolved to %q then %q; expected a stable result", first, got)
		}
	}
}

// dataRecorderFor drives getData far enough to see how the page is handled.
func dataRecorderFor(t *testing.T, rawQuery string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/data?"+rawQuery, nil)
	c.Request.Header.Set("X-AUTH-TOKEN", "11111111-1111-4111-8111-111111111111")

	getData(nil)(c)
	return recorder
}

// The data endpoint has no load-everything sentinel, so pages below 1 are
// invalid. They previously became a negative OFFSET and surfaced as a 500.
func TestGetDataRejectsPagesBelowOne(t *testing.T) {
	for _, rawQuery := range []string{"page=0", "page=-1", "page=-5"} {
		t.Run(rawQuery, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("%s reached the database instead of being rejected: %v", rawQuery, r)
				}
			}()

			recorder := dataRecorderFor(t, rawQuery)
			if recorder.Code != http.StatusBadRequest {
				t.Errorf("status = %d, expected %d for %s", recorder.Code, http.StatusBadRequest, rawQuery)
			}
			if !strings.Contains(recorder.Body.String(), "Invalid page number") {
				t.Errorf("body = %q, expected an invalid page message", recorder.Body.String())
			}
		})
	}
}

func TestGetDataAcceptsValidPage(t *testing.T) {
	for _, rawQuery := range []string{"page=1", "page=3", ""} {
		t.Run("query="+rawQuery, func(t *testing.T) {
			defer func() {
				// Reaching the nil DB proves the page passed validation.
				_ = recover()
			}()

			recorder := dataRecorderFor(t, rawQuery)
			if recorder.Code == http.StatusBadRequest {
				t.Errorf("%q was rejected, expected it to be accepted", rawQuery)
			}
		})
	}
}

// An unusable filter used to be ignored, returning every request instead of the
// ones asked for.
func TestGetDataRejectsInvalidFilters(t *testing.T) {
	tests := map[string]string{
		"status=abc":          "status",
		"status=9999":         "status",
		"date=yesterday":      "date",
		"dateFrom=01/02/2024": "dateFrom",
		"date_to=2024-13-40":  "dateTo",
		"ip=not-an-ip":        "ipAddress",
		"location=England":    "location",
	}
	for rawQuery, name := range tests {
		t.Run(rawQuery, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("%s reached the database instead of being rejected: %v", rawQuery, r)
				}
			}()

			recorder := dataRecorderFor(t, rawQuery)
			if recorder.Code != http.StatusBadRequest {
				t.Errorf("status = %d, expected %d", recorder.Code, http.StatusBadRequest)
			}
			if want := "Invalid " + name + "."; !strings.Contains(recorder.Body.String(), want) {
				t.Errorf("body = %q, expected it to contain %q", recorder.Body.String(), want)
			}
		})
	}
}

func TestInvalidFilterAcceptsUsableFilters(t *testing.T) {
	query := queryLookup{
		"status": "404", "date": "2024-01-02", "datefrom": "2024-01-01", "dateto": "2024-01-31",
		"ip": "203.0.113.7", "location": "GB", "hostname": "example.com", "userid": "user-1",
	}
	if name := invalidFilter(query); name != "" {
		t.Errorf("rejected a valid %s", name)
	}
	if name := invalidFilter(queryLookup{}); name != "" {
		t.Errorf("rejected %s when no filter was supplied", name)
	}
}

func TestGetQueriesFromRequestStatus(t *testing.T) {
	tests := map[string]int{
		"status=200": 200,
		"status=404": 404,
		"status=abc": 0, // unparseable falls back to 0 (no status filter)
		"":           0, // absent
	}
	for rawQuery, want := range tests {
		t.Run("query="+rawQuery, func(t *testing.T) {
			if got := queriesFor(t, rawQuery).status; got != want {
				t.Errorf("status for %q = %d, want %d", rawQuery, got, want)
			}
		})
	}
}

func TestGetQueriesFromRequestCompactFlag(t *testing.T) {
	if !queriesFor(t, "compact=true").compact {
		t.Error("compact=true should enable the compact response")
	}
	// Only the exact value "true" enables it; everything else stays off.
	for _, rawQuery := range []string{"", "compact=false", "compact=1", "compact=yes", "compact=TRUE"} {
		t.Run("off/"+rawQuery, func(t *testing.T) {
			if queriesFor(t, rawQuery).compact {
				t.Errorf("%q should not enable compact", rawQuery)
			}
		})
	}
}

func getDataResponse(t *testing.T, token string) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/data", nil)
	if token != "" {
		c.Request.Header.Set("X-AUTH-TOKEN", token)
	}
	getData(nil)(c)
	return recorder
}

func TestGetDataRejectsMissingAPIKey(t *testing.T) {
	recorder := getDataResponse(t, "")
	if recorder.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", recorder.Code, http.StatusBadRequest)
	}
	if !strings.Contains(recorder.Body.String(), "API key required") {
		t.Errorf("body = %q, want an 'API key required' message", recorder.Body.String())
	}
}

func TestGetDataRejectsInvalidAPIKeyFormat(t *testing.T) {
	recorder := getDataResponse(t, "not-a-uuid")
	if recorder.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", recorder.Code, http.StatusBadRequest)
	}
	if !strings.Contains(recorder.Body.String(), "Invalid API key format") {
		t.Errorf("body = %q, want an invalid-format message", recorder.Body.String())
	}
}

func TestGetDataRejectsHugePage(t *testing.T) {
	// A page beyond maxPageNumber would overflow (page-1)*pageSize into a
	// negative OFFSET, so it must be rejected before reaching the database.
	for _, rawQuery := range []string{"page=9223372036854775807", "page=10000001"} {
		t.Run(rawQuery, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("%s reached the database instead of being rejected: %v", rawQuery, r)
				}
			}()
			if recorder := dataRecorderFor(t, rawQuery); recorder.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400 for %s", recorder.Code, rawQuery)
			}
		})
	}
}

func TestNormalizeQueryKeyUnicode(t *testing.T) {
	cases := map[string]string{
		"___---":  "", // only separators collapse to empty
		"User_ID": "userid",
		"ÉÀ":      "éà", // unicode letters are lowercased
		"a-1_b":   "a1b",
	}
	for in, want := range cases {
		if got := normalizeQueryKey(in); got != want {
			t.Errorf("normalizeQueryKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeQueryKey(t *testing.T) {
	tests := []struct {
		name     string
		expected string
	}{
		{"userId", "userid"},
		{"userID", "userid"},
		{"user_id", "userid"},
		{"USER_ID", "userid"},
		{"user-id", "userid"},
		{"ipAddress", "ipaddress"},
		{"ip_address", "ipaddress"},
		{"dateFrom", "datefrom"},
		{"page", "page"},
		{"", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeQueryKey(tt.name); got != tt.expected {
				t.Errorf("normalizeQueryKey(%q) = %q, expected %q", tt.name, got, tt.expected)
			}
		})
	}
}
