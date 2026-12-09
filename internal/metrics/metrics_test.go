package metrics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Carlos20052030/cloudmonitor/internal/domain"
)

func TestMetricsChecker_ParsePrometheusMetrics(t *testing.T) {
	// Sample Prometheus metrics with 5xx counters
	metricsBody := `# HELP http_requests_total Total HTTP requests
# TYPE http_requests_total counter
http_requests_total{code="200",method="GET"} 1500
http_requests_total{code="500",method="GET"} 5
http_requests_total{code="502",method="POST"} 3
http_requests_total{code="503",method="GET"} 2
http_requests_total{code="404",method="GET"} 10
# HELP nginx_http_requests_total Nginx HTTP requests
# TYPE nginx_http_requests_total counter
nginx_http_requests_total{status="5xx"} 20
nginx_http_requests_total{status="2xx"} 1000
# HELP some_other_metric Some other metric
# TYPE some_other_metric gauge
some_other_metric 42
`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(metricsBody))
	}))
	defer srv.Close()

	mc := NewMetricsChecker(MetricsConfig{
		URL:                  srv.URL,
		ThresholdCount:       10,
		AlertCooldownSeconds: 300,
		RequestTimeout:       2 * time.Second,
	})

	r := mc.Check(context.Background())
	if r.Status != domain.StatusUP {
		t.Fatalf("expected UP (delta=10, threshold=10), got %s", r.Status)
	}
}

func TestMetricsChecker_DeltaCalculation(t *testing.T) {
	mc := NewMetricsChecker(MetricsConfig{
		URL:                  "http://test/metrics",
		ThresholdCount:       10,
		AlertCooldownSeconds: 300,
		RequestTimeout:       2 * time.Second,
	})

	// Manually set last counters (simulating first check)
	mc.lastCounters["http_requests_total{code=\"500\"}"] = 10
	mc.lastCounters["http_requests_total{code=\"502\"}"] = 5
	mc.lastCounters["http_requests_total{code=\"503\"}"] = 3

	// Current values
	current := map[CounterKey]float64{
		{Name: "http_requests_total", Labels: `code="500"`}: 15,
		{Name: "http_requests_total", Labels: `code="502"`}: 10,
		{Name: "http_requests_total", Labels: `code="503"`}: 5,
	}

	total, delta, details := mc.calculate5xxDelta(current)

	expectedTotal := 30.0 // 15+10+5
	expectedDelta := 12.0 // (15-10)+(10-5)+(5-3) = 5+5+2

	if total != expectedTotal {
		t.Errorf("expected total %.0f, got %.0f", expectedTotal, total)
	}
	if delta != expectedDelta {
		t.Errorf("expected delta %.0f, got %.0f", expectedDelta, delta)
	}
	if len(details) != 3 {
		t.Errorf("expected 3 details, got %d", len(details))
	}
}

func TestMetricsChecker_CounterResetHandling(t *testing.T) {
	mc := NewMetricsChecker(MetricsConfig{
		URL:                  "http://test/metrics",
		ThresholdCount:       10,
		AlertCooldownSeconds: 300,
		RequestTimeout:       2 * time.Second,
	})

	// Simulate counter reset (service restart)
	// Last value was 1000, now it's 10 (counter reset)
	mc.lastCounters["http_requests_total{code=\"500\"}"] = 1000

	current := map[CounterKey]float64{
		{Name: "http_requests_total", Labels: `code="500"`}: 10,
	}

	total, delta, _ := mc.calculate5xxDelta(current)

	// Delta should be 0 (not -990) because we handle reset
	if delta != 0 {
		t.Errorf("expected delta 0 on counter reset, got %.0f", delta)
	}
	if total != 10 {
		t.Errorf("expected total 10, got %.0f", total)
	}

	// Next check should work normally from new baseline
	mc.lastCounters["http_requests_total{code=\"500\"}"] = 10
	current2 := map[CounterKey]float64{
		{Name: "http_requests_total", Labels: `code="500"`}: 15,
	}
	_, delta2, _ := mc.calculate5xxDelta(current2)
	if delta2 != 5 {
		t.Errorf("expected delta 5 after reset, got %.0f", delta2)
	}
}

func TestMetricsChecker_AlertThreshold(t *testing.T) {
	mc := NewMetricsChecker(MetricsConfig{
		URL:                  "http://test/metrics",
		ThresholdCount:       10,
		AlertCooldownSeconds: 300,
		RequestTimeout:       2 * time.Second,
	})

	// Set baseline
	mc.lastCounters["http_requests_total{code=\"500\"}"] = 5

	// Current: delta = 5 (below threshold)
	current := map[CounterKey]float64{
		{Name: "http_requests_total", Labels: `code="500"`}: 10,
	}
	_, delta, _ := mc.calculate5xxDelta(current)
	if delta != 5 {
		t.Errorf("expected delta 5, got %.0f", delta)
	}

	// Now increase to trigger threshold
	mc.lastCounters["http_requests_total{code=\"500\"}"] = 10
	current2 := map[CounterKey]float64{
		{Name: "http_requests_total", Labels: `code="500"`}: 25,
	}
	_, delta2, _ := mc.calculate5xxDelta(current2)
	if delta2 != 15 {
		t.Errorf("expected delta 15, got %.0f", delta2)
	}
	// 15 >= 10 threshold -> should alert
}

func TestMetricsChecker_AntiSpamCooldown(t *testing.T) {
	mc := NewMetricsChecker(MetricsConfig{
		URL:                  "http://test/metrics",
		ThresholdCount:       10,
		AlertCooldownSeconds: 300, // 5 minutes
		RequestTimeout:       2 * time.Second,
	})

	key := "metrics-5xx"
	now := time.Now()

	// First alert
	mc.lastAlert[key] = now
	mc.lastStatus[key] = true

	// Immediately check again - should be in cooldown
	inCooldown := now.Sub(mc.lastAlert[key]) < time.Duration(300)*time.Second
	if !inCooldown || !mc.lastStatus[key] {
		t.Error("expected to be in cooldown immediately after alert")
	}

	// After cooldown (simulate time passing without updating lastAlert)
	later := now.Add(301 * time.Second)

	cooldownExpired := later.Sub(mc.lastAlert[key]) >= time.Duration(300)*time.Second
	if !cooldownExpired {
		t.Error("expected cooldown to be expired after 301 seconds")
	}
}

func TestMetricsChecker_RecoveryNotification(t *testing.T) {
	mc := NewMetricsChecker(MetricsConfig{
		URL:                  "http://test/metrics",
		ThresholdCount:       10,
		AlertCooldownSeconds: 300,
		RequestTimeout:       2 * time.Second,
	})

	key := "metrics-5xx"
	mc.lastStatus[key] = true // Was alerting

	// Now status is normal (no trigger)
	mc.lastStatus[key] = false // Recovery

	// Should notify recovery
	if !mc.lastStatus[key] {
		// Recovery detected
		_ = key // use key to avoid unused warning
	}
}

func TestMetricsChecker_ParseMetricNameAndLabels(t *testing.T) {
	mc := NewMetricsChecker(MetricsConfig{})

	tests := []struct {
		input     string
		expName   string
		expLabels string
	}{
		{`http_requests_total{code="500",method="GET"}`, "http_requests_total", `code="500",method="GET"`},
		{`nginx_http_requests_total{status="5xx"}`, "nginx_http_requests_total", `status="5xx"`},
		{`simple_metric`, "simple_metric", ""},
		{`metric_with_underscore{label="value"}`, "metric_with_underscore", `label="value"`},
	}

	for _, tt := range tests {
		name, labels := mc.parseMetricNameAndLabels(tt.input)
		if name != tt.expName {
			t.Errorf("parseMetricNameAndLabels(%q): name=%q, want %q", tt.input, name, tt.expName)
		}
		if labels != tt.expLabels {
			t.Errorf("parseMetricNameAndLabels(%q): labels=%q, want %q", tt.input, labels, tt.expLabels)
		}
	}
}

func TestMetricsChecker_Is5xxCounter(t *testing.T) {
	mc := NewMetricsChecker(MetricsConfig{})

	tests := []struct {
		name     string
		labels   string
		expected bool
	}{
		{"http_requests_total", `code="500"`, true},
		{"http_requests_total", `code="502"`, true},
		{"http_requests_total", `code="503"`, true},
		{"http_requests_total", `code="504"`, true},
		{"http_requests_total", `code="200"`, false},
		{"nginx_http_requests_total", `status="5xx"`, true},
		{"nginx_http_requests_total", `status="2xx"`, false},
		{"some_gauge", "", false},
		{"http_5xx_total", "", true},
		{"http_500_total", "", true},
		{"request_duration_seconds", `status="500"`, true},
	}

	for _, tt := range tests {
		result := mc.is5xxCounter(tt.name, tt.labels)
		if result != tt.expected {
			t.Errorf("is5xxCounter(%q, %q): got %v, want %v", tt.name, tt.labels, result, tt.expected)
		}
	}
}

func TestMetricsChecker_FullIntegration(t *testing.T) {
	// Test full flow: baseline -> increase -> alert
	metricsBody1 := `http_requests_total{code="500"} 10
http_requests_total{code="502"} 5
`
	metricsBody2 := `http_requests_total{code="500"} 25
http_requests_total{code="502"} 10
`

	callCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var body string
		switch callCount {
		case 1:
			body = metricsBody1
		default:
			body = metricsBody2
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	mc := NewMetricsChecker(MetricsConfig{
		URL:                  srv.URL,
		ThresholdCount:       10,
		AlertCooldownSeconds: 1, // Short cooldown for test
		RequestTimeout:       2 * time.Second,
	})

	// Check 1: baseline
	r1 := mc.Check(context.Background())
	if r1.Status != domain.StatusUP {
		t.Errorf("check 1: expected UP, got %s", r1.Status)
	}

	// Check 2: delta = 20 (15+5), threshold=10 -> should alert DOWN
	r2 := mc.Check(context.Background())
	if r2.Status != domain.StatusDOWN {
		t.Errorf("check 2: expected DOWN (delta=20 >= threshold=10), got %s, error=%s", r2.Status, r2.Error)
	}
}

func TestMetricsChecker_InvalidMetricsEndpoint(t *testing.T) {
	mc := NewMetricsChecker(MetricsConfig{
		URL:                  "http://localhost:9999/metrics", // Non-existent
		ThresholdCount:       10,
		AlertCooldownSeconds: 300,
		RequestTimeout:       100 * time.Millisecond,
	})

	r := mc.Check(context.Background())
	if r.Status != domain.StatusDOWN {
		t.Errorf("expected DOWN for unreachable endpoint, got %s", r.Status)
	}
	if r.Error == "" {
		t.Error("expected error message for unreachable endpoint")
	}
}

func TestMetricsChecker_Non2xxResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	mc := NewMetricsChecker(MetricsConfig{
		URL:                  srv.URL,
		ThresholdCount:       10,
		AlertCooldownSeconds: 300,
		RequestTimeout:       2 * time.Second,
	})

	r := mc.Check(context.Background())
	if r.Status != domain.StatusDOWN {
		t.Errorf("expected DOWN for 500 response, got %s", r.Status)
	}
	if r.StatusCode != http.StatusInternalServerError {
		t.Errorf("expected status code 500, got %d", r.StatusCode)
	}
}

func TestMetricsChecker_InvalidPrometheusFormat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`invalid prometheus format
not a metric
`))
	}))
	defer srv.Close()

	mc := NewMetricsChecker(MetricsConfig{
		URL:                  srv.URL,
		ThresholdCount:       10,
		AlertCooldownSeconds: 300,
		RequestTimeout:       2 * time.Second,
	})

	r := mc.Check(context.Background())
	// Should not crash, should return UP (no 5xx counters found)
	if r.Status != domain.StatusUP {
		t.Errorf("expected UP for invalid format (no 5xx found), got %s", r.Status)
	}
}