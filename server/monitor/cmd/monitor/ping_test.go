package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// Each cycle uses a new client, so connections it left idle used to stay open
// until the remote server closed them.
func TestPingMonitoredClosesConnections(t *testing.T) {
	var opened, closed atomic.Int64
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			opened.Add(1)
		case http.StateClosed:
			closed.Add(1)
		}
	}
	server.Start()
	defer server.Close()

	// The real client refuses loopback addresses, so use a plain transport.
	client := http.Client{Transport: &http.Transport{}}
	results := pingMonitored(context.Background(), client, []MonitorRow{
		{URL: server.URL, Ping: true},
		{URL: server.URL, Ping: false},
	})
	for _, r := range results {
		if r.err != nil {
			t.Fatal(r.err)
		}
	}

	deadline := time.Now().Add(2 * time.Second)
	for closed.Load() < opened.Load() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if o, c := opened.Load(), closed.Load(); o == 0 || c != o {
		t.Errorf("%d connections opened, %d closed", o, c)
	}
}

// Once shutdown starts, pings still queued shouldn't be attempted.
func TestPingMonitoredStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	monitored := []MonitorRow{{URL: "http://example.invalid"}, {URL: "http://example.invalid"}}
	if results := pingMonitored(ctx, http.Client{}, monitored); len(results) != 0 {
		t.Errorf("%d pings attempted after cancellation", len(results))
	}
}
