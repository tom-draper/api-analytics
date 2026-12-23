package core

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"
)

var httpClient = &http.Client{Timeout: 10 * time.Second}

const DefaultServerURL string = "https://www.apianalytics-server.com/"

const (
	// maxBatchSize is the most requests the logger stores from a single post;
	// it silently discards the rest.
	maxBatchSize = 2000
	// maxBuffered bounds memory use during an outage or a burst of traffic. A full
	// buffer is five posts, which stays within the logger's limit of ten per
	// minute for each API key.
	maxBuffered = 5 * maxBatchSize
)

type pushResult int

const (
	pushAccepted pushResult = iota
	pushRetry               // temporary failure: keep the batch and try again later
	pushRejected            // the logger will never accept this batch
)

type Client struct {
	apiKey       string
	framework    string
	privacyLevel int
	endpointURL  string

	requestChannel chan RequestData
	done           chan struct{}
	finished       chan struct{}
	shutdownOnce   sync.Once
}

type Payload struct {
	APIKey       string        `json:"api_key"`
	Requests     []RequestData `json:"requests"`
	Framework    string        `json:"framework"`
	PrivacyLevel int           `json:"privacy_level"`
}

type RequestData struct {
	Hostname     string `json:"hostname"`
	IPAddress    string `json:"ip_address"`
	Path         string `json:"path"`
	UserAgent    string `json:"user_agent"`
	Method       string `json:"method"`
	ResponseTime int64  `json:"response_time"`
	Status       int    `json:"status"`
	UserID       string `json:"user_id"`
	CreatedAt    string `json:"created_at"`
}

func NewClient(apiKey string, framework string, privacyLevel int, serverURL string) *Client {
	if apiKey == "" {
		log.Println("Failed to create new API Analytics client: API key is required")
		return nil
	}

	getEndpointURL := func(serverURL string) string {
		if serverURL == "" {
			return DefaultServerURL + "api/log-request"
		}
		if serverURL[len(serverURL)-1] == '/' {
			return serverURL + "api/log-request"
		}
		return serverURL + "/api/log-request"
	}

	client := &Client{
		apiKey:         apiKey,
		framework:      framework,
		privacyLevel:   privacyLevel,
		endpointURL:    getEndpointURL(serverURL),
		requestChannel: make(chan RequestData, 1000),
		done:           make(chan struct{}),
		finished:       make(chan struct{}),
	}

	go client.worker()
	return client
}

func (c *Client) LogRequest(request RequestData) {
	if c == nil || c.apiKey == "" {
		return
	}

	select {
	case c.requestChannel <- request:
	default:
		log.Println("API Analytics: request buffer full, dropping request")
	}
}

func (c *Client) worker() {
	// Signal Shutdown() callers once the final flush has completed.
	defer close(c.finished)

	var requests []RequestData
	dropped := 0
	add := func(request RequestData) {
		if len(requests) >= maxBuffered {
			dropped++
			return
		}
		requests = append(requests, request)
	}

	// Uploads run in the background so that a slow logger does not stop the
	// worker from emptying requestChannel. At most one runs at a time, and it
	// reports back the requests to retry.
	unsent := make(chan []RequestData, 1)
	uploading := false
	restore := func(retry []RequestData) {
		uploading = false
		newer := requests
		requests = retry
		for _, request := range newer {
			add(request)
		}
	}

	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	for {
		select {
		case request := <-c.requestChannel:
			add(request)

		case retry := <-unsent:
			restore(retry)

		case <-ticker.C:
			if dropped > 0 {
				log.Printf("API Analytics: request buffer full, dropped %d requests", dropped)
				dropped = 0
			}
			if len(requests) > 0 && !uploading {
				uploading = true
				batch := requests
				requests = nil
				go func() { unsent <- c.flush(batch) }()
			}

		case <-c.done:
			if uploading {
				restore(<-unsent)
			}
			// Drain any requests still sitting in the channel
			for len(c.requestChannel) > 0 {
				add(<-c.requestChannel)
			}
			c.flush(requests)
			return
		}
	}
}

// flush uploads requests in batches the logger accepts in full, and returns
// those to retry later. It stops at the first temporary failure, as the batches
// after it would most likely fail too.
func (c *Client) flush(requests []RequestData) []RequestData {
	for len(requests) > 0 {
		n := min(len(requests), maxBatchSize)
		if c.pushRequests(requests[:n]) == pushRetry {
			return requests
		}
		requests = requests[n:]
	}
	return nil
}

func (c *Client) pushRequests(requests []RequestData) pushResult {
	data := Payload{
		APIKey:       c.apiKey,
		Requests:     requests,
		Framework:    c.framework,
		PrivacyLevel: c.privacyLevel,
	}
	body, err := json.Marshal(data)
	if err != nil {
		log.Printf("Failed to send requests: %v", err)
		return pushRejected
	}
	resp, err := httpClient.Post(c.endpointURL, "application/json", bytes.NewBuffer(body))
	if err != nil {
		log.Printf("Failed to send requests: %v", err)
		return pushRetry
	}
	defer resp.Body.Close()
	// The logging endpoint returns 201 Created on success; treat any 2xx as
	// success so a normal upload is not logged as an error.
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return pushAccepted
	}
	log.Printf("Server responded with status: %d", resp.StatusCode)
	// Client errors such as an invalid API key fail the same way every time, so
	// retrying them would only hold on to the memory.
	if resp.StatusCode >= 400 && resp.StatusCode < 500 &&
		resp.StatusCode != http.StatusRequestTimeout && resp.StatusCode != http.StatusTooManyRequests {
		return pushRejected
	}
	return pushRetry
}

// Shutdown flushes any buffered requests and blocks until that final upload has
// completed, so callers can drain the client on graceful exit without losing the
// last batch. It is safe to call more than once and from multiple goroutines.
func (c *Client) Shutdown() {
	if c == nil {
		return
	}
	c.shutdownOnce.Do(func() {
		close(c.done)
	})
	<-c.finished
}
