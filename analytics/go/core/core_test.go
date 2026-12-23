package core

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func loadEnv(filename string) error {
	file, err := os.Open(filename)
	if err != nil {
		return err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue // Skip empty lines or comments
		}

		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue // Skip malformed lines
		}

		key := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])
		os.Setenv(key, value)
	}

	return scanner.Err()
}

func getTestClient(serverURL string) *Client {
	apiKey := os.Getenv("API_KEY")
	if apiKey == "" {
		// NewClient requires a non-empty key. These tests exercise batching and
		// transport, not authentication, so a placeholder is sufficient and lets
		// the suite run without a configured API_KEY.
		apiKey = "test-api-key"
	}
	return NewClient(apiKey, "Gin", 0, serverURL)
}

func TestMain(m *testing.M) {
	// Load environment variables before running tests. The .env file is
	// optional so the suite runs in CI (and locally) without one; only a
	// malformed file is treated as fatal.
	if err := loadEnv(".env"); err != nil && !os.IsNotExist(err) {
		panic("Failed to load .env file: " + err.Error())
	}

	os.Exit(m.Run())
}

func TestNewClient(t *testing.T) {
	client := getTestClient("")
	if client == nil {
		t.Fatalf("Expected client to be initialized, got nil")
	}

	if client.endpointURL != DefaultServerURL+"api/log-request" {
		t.Errorf("Expected endpointURL to be '%s', got '%s'", DefaultServerURL+"api/log-request", client.endpointURL)
	}
}

func TestLogRequest(t *testing.T) {
	// No worker, which would otherwise race this test to empty the channel.
	client := &Client{apiKey: "test-api-key", requestChannel: make(chan RequestData, 1)}

	req := RequestData{
		Hostname:     "localhost",
		IPAddress:    "127.0.0.1",
		Path:         "/test",
		UserAgent:    "test-agent",
		Method:       "GET",
		ResponseTime: 200,
		Status:       200,
		UserID:       "test-user",
		CreatedAt:    time.Now().Format(time.RFC3339),
	}

	client.LogRequest(req)

	select {
	case r := <-client.requestChannel:
		if r != req {
			t.Errorf("Expected logged request to be %+v, got %+v", req, r)
		}
	default:
		t.Error("Expected request to be logged but channel was empty")
	}
}

func TestWorkerPushing(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping: waits on the 1-minute worker flush interval")
	}
	req1 := RequestData{
		Hostname:     "localhost",
		IPAddress:    "127.0.0.1",
		Path:         "/test",
		UserAgent:    "test-agent",
		Method:       "GET",
		ResponseTime: 200,
		Status:       200,
		UserID:       "test-user-1",
		CreatedAt:    time.Now().Format(time.RFC3339),
	}
	req2 := RequestData{
		Hostname:     "localhost",
		IPAddress:    "127.0.0.1",
		Path:         "/test",
		UserAgent:    "test-agent",
		Method:       "GET",
		ResponseTime: 200,
		Status:       200,
		UserID:       "test-user-2",
		CreatedAt:    time.Now().Format(time.RFC3339),
	}

	requests := []RequestData{}
	serverTriggerCount := 0
	var mu sync.Mutex

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only handle requests to /api/log-request
		if r.URL.Path != "/api/log-request" {
			t.Errorf("Expected to hit /api/log-request, but got %s", r.URL.Path)
			http.Error(w, "Not Found", http.StatusNotFound)
			return
		}

		var payload Payload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("Failed to decode payload: %v", err)
		}

		mu.Lock()
		requests = append(requests, payload.Requests...)
		serverTriggerCount++
		mu.Unlock()

		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	client := getTestClient(ts.URL)
	if client == nil {
		t.Fatalf("Expected client to be initialized, got nil")
	}

	client.LogRequest(req1)
	client.LogRequest(req2)

	// Wait 1 minute for worker to begin pushing requests
	time.Sleep(time.Minute)
	// Allow worker to process requests
	time.Sleep(time.Second)

	client.Shutdown()

	if serverTriggerCount == 0 {
		t.Errorf("Server was not triggered")
	} else if serverTriggerCount != 1 {
		t.Errorf("Expected server to be triggered once, got %d", serverTriggerCount)
	}

	if len(requests) != 2 {
		t.Errorf("Expected 2 requests to be pushed, got %d", len(requests))
	}

	if requests[0].UserID == requests[1].UserID {
		t.Errorf("Expected requests to have different user IDs, got %s", requests[0].UserID)
	}

	if requests[0].UserID != req1.UserID || requests[1].UserID != req2.UserID {
		t.Errorf("Pushed requests do not match logged requests")
	}
}

func TestWorkerPushingMultiple(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping: waits on the 1-minute worker flush interval")
	}
	req1 := RequestData{
		Hostname:     "localhost",
		IPAddress:    "127.0.0.1",
		Path:         "/test",
		UserAgent:    "test-agent",
		Method:       "GET",
		ResponseTime: 200,
		Status:       200,
		UserID:       "test-user-1",
		CreatedAt:    time.Now().Format(time.RFC3339),
	}
	req2 := RequestData{
		Hostname:     "localhost",
		IPAddress:    "127.0.0.1",
		Path:         "/test",
		UserAgent:    "test-agent",
		Method:       "GET",
		ResponseTime: 200,
		Status:       200,
		UserID:       "test-user-2",
		CreatedAt:    time.Now().Format(time.RFC3339),
	}
	req3 := RequestData{
		Hostname:     "localhost",
		IPAddress:    "127.0.0.1",
		Path:         "/test",
		UserAgent:    "test-agent",
		Method:       "GET",
		ResponseTime: 200,
		Status:       200,
		UserID:       "test-user-3",
		CreatedAt:    time.Now().Format(time.RFC3339),
	}

	requests := []RequestData{}
	serverTriggerCount := 0
	var mu sync.Mutex

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only handle requests to /api/log-request
		if r.URL.Path != "/api/log-request" {
			t.Errorf("Expected to hit /api/log-request, but got %s", r.URL.Path)
			http.Error(w, "Not Found", http.StatusNotFound)
			return
		}

		var payload Payload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("Failed to decode payload: %v", err)
		}

		mu.Lock()
		requests = append(requests, payload.Requests...)
		serverTriggerCount++
		mu.Unlock()

		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	client := getTestClient(ts.URL)
	if client == nil {
		t.Fatalf("Expected client to be initialized, got nil")
	}

	client.LogRequest(req1)
	client.LogRequest(req2)

	// Wait 1 minute for worker to begin pushing requests
	time.Sleep(time.Minute)
	// Allow worker to process requests
	time.Sleep(time.Second)

	client.LogRequest(req3)

	// Wait 1 minute for worker to begin pushing requests
	time.Sleep(time.Minute)
	// Allow worker to process requests
	time.Sleep(time.Second)

	client.Shutdown()

	if serverTriggerCount == 0 {
		t.Errorf("Server was not triggered")
	} else if serverTriggerCount != 2 {
		t.Errorf("Expected server to be triggered twice, got %d", serverTriggerCount)
	}

	if len(requests) != 3 {
		t.Errorf("Expected 2 requests to be pushed, got %d", len(requests))
	}

	if requests[0].UserID == requests[1].UserID || requests[1].UserID == requests[2].UserID || requests[0].UserID == requests[2].UserID {
		t.Errorf("Expected requests to have different user IDs, got %s, %s, %s", requests[0].UserID, requests[1].UserID, requests[2].UserID)
	}

	if requests[0].UserID != req1.UserID || requests[1].UserID != req2.UserID || requests[2].UserID != req3.UserID {
		t.Errorf("Pushed requests do not match logged requests")
	}
}

func TestClientShutdown(t *testing.T) {
	var mu sync.Mutex
	var received []RequestData
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload Payload
		if err := json.NewDecoder(r.Body).Decode(&payload); err == nil {
			mu.Lock()
			received = append(received, payload.Requests...)
			mu.Unlock()
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	client := getTestClient(ts.URL)
	if client == nil {
		t.Fatalf("Expected client to be initialized, got nil")
	}

	req := RequestData{
		Hostname:     "localhost",
		IPAddress:    "127.0.0.1",
		Path:         "/test",
		UserAgent:    "test-agent",
		Method:       "GET",
		ResponseTime: 200,
		Status:       200,
		UserID:       "user-1",
		CreatedAt:    time.Now().Format(time.RFC3339),
	}
	client.LogRequest(req)

	// Shutdown blocks until the buffered request has been flushed.
	client.Shutdown()

	mu.Lock()
	got := len(received)
	mu.Unlock()
	if got != 1 {
		t.Errorf("Expected 1 flushed request after shutdown, got %d", got)
	}

	// The worker should have drained the buffered channel before returning.
	select {
	case req, open := <-client.requestChannel:
		if open {
			t.Errorf("Expected request channel to be drained after shutdown, got %v", req)
		}
	default:
		// Drained as expected
	}
}

func TestPushRequestsClassifiesServerResponse(t *testing.T) {
	expected := map[int]pushResult{
		http.StatusCreated:               pushAccepted,
		http.StatusBadRequest:            pushRejected,
		http.StatusUnauthorized:          pushRejected,
		http.StatusRequestEntityTooLarge: pushRejected,
		http.StatusRequestTimeout:        pushRetry,
		http.StatusTooManyRequests:       pushRetry,
		http.StatusServiceUnavailable:    pushRetry,
	}
	for status, result := range expected {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
		}))
		client := &Client{apiKey: "test-api-key", framework: "Gin", endpointURL: ts.URL}
		if got := client.pushRequests([]RequestData{{Path: "/"}}); got != result {
			t.Errorf("status %d: expected result %d, got %d", status, result, got)
		}
		ts.Close()
	}
}

func TestFlushSplitsBatchesAndKeepsUnsent(t *testing.T) {
	var sizes []int
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload Payload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("Failed to decode payload: %v", err)
		}
		sizes = append(sizes, len(payload.Requests))
		if len(sizes) == 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer ts.Close()

	client := &Client{apiKey: "test-api-key", framework: "Gin", endpointURL: ts.URL}
	unsent := client.flush(make([]RequestData, 2*maxBatchSize+5))
	if len(unsent) != maxBatchSize+5 {
		t.Fatalf("Expected %d unsent requests, got %d", maxBatchSize+5, len(unsent))
	}
	if unsent = client.flush(unsent); len(unsent) != 0 {
		t.Errorf("Expected every request to be sent, got %d unsent", len(unsent))
	}
	if want := []int{maxBatchSize, maxBatchSize, maxBatchSize, 5}; !slices.Equal(sizes, want) {
		t.Errorf("Expected batch sizes %v, got %v", want, sizes)
	}
}

func TestPerformanceLogRequests(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping: waits on the 1-minute worker flush interval")
	}
	requests := []RequestData{}
	serverTriggerCount := 0
	var mu sync.Mutex

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only handle requests to /api/log-request
		if r.URL.Path != "/api/log-request" {
			t.Errorf("Expected to hit /api/log-request, but got %s", r.URL.Path)
			http.Error(w, "Not Found", http.StatusNotFound)
			return
		}

		var payload Payload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("Failed to decode payload: %v", err)
		}

		mu.Lock()
		requests = append(requests, payload.Requests...)
		serverTriggerCount++
		mu.Unlock()

		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	client := getTestClient(ts.URL)
	if client == nil {
		t.Fatalf("Expected client to be initialized, got nil")
	}
	defer client.Shutdown()

	req := RequestData{
		Hostname:     "localhost",
		IPAddress:    "127.0.0.1",
		Path:         "/test",
		UserAgent:    "test-agent",
		Method:       "GET",
		ResponseTime: 200,
		Status:       200,
		UserID:       "user-1",
		CreatedAt:    time.Now().Format(time.RFC3339),
	}

	// Measure time to process all requests
	start := time.Now()

	// Generate and log thousands of requests
	numRequests := 10000
	for i := 0; i < numRequests; i++ {
		client.LogRequest(req)
	}

	loggingTime := time.Since(start)

	t.Logf("Processed %d requests in %s, 1 request per %s", numRequests, loggingTime, loggingTime/time.Duration(numRequests))

	if loggingTime > 1*time.Second {
		t.Errorf("Performance test took too long: %s", loggingTime)
	}

	// Wait 1 minute for worker to begin pushing requests
	time.Sleep(time.Minute)
	// Allow worker to process requests
	time.Sleep(time.Second)

	// For if implementation changes...
	// If requests are pushed on request - final request to force a push
	// Time this request as may be longer if triggering a push to server
	start = time.Now()
	client.LogRequest(req)
	loggingTime = time.Since(start)

	t.Logf("Processed subsequent request in %s", loggingTime)

	if loggingTime > time.Millisecond*100 {
		t.Errorf("Performance test took too long: %s", loggingTime)
	}

	// LogRequest is non-blocking and drops requests when the buffer is full, so a
	// burst larger than the channel capacity is delivered best-effort: some may be
	// dropped, but the client must never invent or duplicate requests.
	delivered := len(requests)

	// Confirm requests were pushed to the server in as few batches as possible
	batches := (delivered + maxBatchSize - 1) / maxBatchSize
	if serverTriggerCount == 0 {
		t.Errorf("Server was not triggered")
	} else if serverTriggerCount != batches {
		t.Errorf("Expected server to be triggered %d times, got %d", batches, serverTriggerCount)
	}

	t.Logf("Delivered %d/%d requests (%d dropped under buffer saturation)", delivered, numRequests, numRequests-delivered)
	if delivered == 0 {
		t.Errorf("Expected at least some requests to be pushed, got 0")
	}
	if delivered > numRequests {
		t.Errorf("Expected no more than %d requests, got %d", numRequests, delivered)
	}
}

func TestPerformanceShutdown(t *testing.T) {
	client := getTestClient("")
	if client == nil {
		t.Fatalf("Expected client to be initialized, got nil")
	}

	start := time.Now()
	client.Shutdown()
	shutdownTime := time.Since(start)

	t.Logf("Shutdown took %s", shutdownTime)

	if shutdownTime > 1*time.Second {
		t.Errorf("Shutdown took too long: %s", shutdownTime)
	}
}
