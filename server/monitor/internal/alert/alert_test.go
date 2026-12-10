package alert

import (
	"errors"
	"strings"
	"testing"

	"github.com/tom-draper/api-analytics/server/email"
)

type fakeSender struct {
	sent []email.Message
	fail bool
}

func (f *fakeSender) Send(m email.Message) error {
	if f.fail {
		return errors.New("provider unavailable")
	}
	f.sent = append(f.sent, m)
	return nil
}

// evaluateTimes runs the same cycle results n times.
func evaluateTimes(a *Alerter, results []Result, n int) {
	for range n {
		a.Evaluate(results)
	}
}

func TestResultDown(t *testing.T) {
	cases := []struct {
		result Result
		want   bool
	}{
		{Result{Status: 200}, false},
		{Result{Status: 301}, false},
		{Result{Status: 404}, false},
		{Result{Status: 499}, false},
		{Result{Status: 500}, true},
		{Result{Status: 503}, true},
		{Result{Err: errors.New("timeout")}, true},
	}
	for _, c := range cases {
		if got := c.result.down(); got != c.want {
			t.Errorf("down(status=%d, err=%v) = %v, want %v", c.result.Status, c.result.Err, got, c.want)
		}
	}
}

func TestAlerterDisabled(t *testing.T) {
	// A nil sender disables alerts even when enabled is true.
	a := New(true, nil, "ops@example.com")
	if a.Enabled() {
		t.Fatal("expected disabled Alerter with a nil sender")
	}
	// An empty recipient also disables.
	if New(true, &fakeSender{}, "").Enabled() {
		t.Fatal("expected disabled Alerter with an empty recipient")
	}
	// Not switched on.
	if New(false, &fakeSender{}, "ops@example.com").Enabled() {
		t.Fatal("expected disabled Alerter when alerts are off")
	}
	// Evaluate on a disabled Alerter must be a safe no-op.
	a.Evaluate([]Result{{URL: "u", Status: 500}})
}

func TestAlerterMessageContent(t *testing.T) {
	fs := &fakeSender{}
	a := New(true, fs, "ops@example.com")

	// A 5xx downtime reports the status code.
	evaluateTimes(a, []Result{{APIKey: "k1", URL: "https://a.example", Status: 503}}, failuresBeforeAlert)
	if len(fs.sent) != 1 {
		t.Fatalf("expected 1 alert, got %d", len(fs.sent))
	}
	if !strings.Contains(fs.sent[0].Body, "HTTP 503") || !strings.Contains(fs.sent[0].Body, "https://a.example") {
		t.Errorf("status alert body missing detail: %q", fs.sent[0].Body)
	}

	// An unreachable URL reports the underlying error.
	evaluateTimes(a, []Result{{APIKey: "k2", URL: "https://b.example", Err: errors.New("dial timeout")}}, failuresBeforeAlert)
	if len(fs.sent) != 2 {
		t.Fatalf("expected 2 alerts, got %d", len(fs.sent))
	}
	if !strings.Contains(fs.sent[1].Body, "unreachable") || !strings.Contains(fs.sent[1].Body, "dial timeout") {
		t.Errorf("unreachable alert body missing detail: %q", fs.sent[1].Body)
	}
}

func TestAlerterTransitions(t *testing.T) {
	fs := &fakeSender{}
	a := New(true, fs, "ops@example.com")
	if !a.Enabled() {
		t.Fatal("expected enabled Alerter")
	}

	up := []Result{{APIKey: "k", URL: "u", Status: 200}}
	down := []Result{{APIKey: "k", URL: "u", Status: 500}}
	stillDown := []Result{{APIKey: "k", URL: "u", Status: 503}}

	// First observation is healthy: no alert.
	a.Evaluate(up)
	if len(fs.sent) != 0 {
		t.Fatalf("expected no alert for a healthy URL, got %d", len(fs.sent))
	}

	// up -> down: one DOWN alert once the failure threshold is reached.
	evaluateTimes(a, down, failuresBeforeAlert)
	if len(fs.sent) != 1 {
		t.Fatalf("expected 1 alert on going down, got %d", len(fs.sent))
	}
	if !strings.Contains(fs.sent[0].Subject, "DOWN") {
		t.Errorf("expected a DOWN subject, got %q", fs.sent[0].Subject)
	}
	if fs.sent[0].To[0] != "ops@example.com" {
		t.Errorf("alert sent to %v", fs.sent[0].To)
	}

	// Staying down does not re-alert.
	a.Evaluate(stillDown)
	if len(fs.sent) != 1 {
		t.Fatalf("expected no repeat alert while still down, got %d", len(fs.sent))
	}

	// down -> up: one recovery alert.
	a.Evaluate(up)
	if len(fs.sent) != 2 {
		t.Fatalf("expected a recovery alert, got %d total", len(fs.sent))
	}
	if !strings.Contains(fs.sent[1].Subject, "recovered") {
		t.Errorf("expected a recovery subject, got %q", fs.sent[1].Subject)
	}
}

func TestAlerterIgnoresSingleBlip(t *testing.T) {
	fs := &fakeSender{}
	a := New(true, fs, "ops@example.com")

	a.Evaluate([]Result{{APIKey: "k", URL: "u", Status: 502}})
	a.Evaluate([]Result{{APIKey: "k", URL: "u", Status: 200}})
	a.Evaluate([]Result{{APIKey: "k", URL: "u", Status: 502}})

	if len(fs.sent) != 0 {
		t.Fatalf("expected no alert for non-consecutive failures, got %d", len(fs.sent))
	}
}

func TestAlerterRetriesFailedSend(t *testing.T) {
	fs := &fakeSender{fail: true}
	a := New(true, fs, "ops@example.com")
	down := []Result{{APIKey: "k", URL: "u", Status: 500}}

	evaluateTimes(a, down, failuresBeforeAlert)
	if len(fs.sent) != 0 {
		t.Fatalf("expected the failing sender to send nothing, got %d", len(fs.sent))
	}

	// The provider recovers: the DOWN alert that failed is sent next cycle.
	fs.fail = false
	a.Evaluate(down)
	if len(fs.sent) != 1 || !strings.Contains(fs.sent[0].Subject, "DOWN") {
		t.Fatalf("expected the DOWN alert to be retried, got %v", fs.sent)
	}
}

func TestAlerterForgetsRemovedMonitors(t *testing.T) {
	fs := &fakeSender{}
	a := New(true, fs, "ops@example.com")

	evaluateTimes(a, []Result{{APIKey: "k", URL: "u", Status: 500}}, failuresBeforeAlert)
	a.Evaluate([]Result{{APIKey: "k", URL: "other", Status: 200}})

	if _, ok := a.state["k|u"]; ok {
		t.Error("state for a monitor missing from the cycle was kept")
	}
}
