package metrics

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Carlos20052030/cloudmonitor/internal/domain"
	"github.com/Carlos20052030/cloudmonitor/internal/notifier"
)

// MetricsConfig holds configuration for metrics monitoring
type MetricsConfig struct {
	URL                  string
	ThresholdCount       int
	ThresholdPercent     float64
	AlertCooldownSeconds int
	RequestTimeout       time.Duration
}

// MetricsChecker fetches and parses Prometheus metrics for 5xx error rates
type MetricsChecker struct {
	client *http.Client
	config MetricsConfig
	// State for delta calculation and anti-spam
	lastCounters map[string]float64
	lastAlert    map[string]time.Time
	lastStatus   map[string]bool // true = alerting, false = normal
}

// CounterKey represents a unique counter identifier
type CounterKey struct {
	Name   string
	Labels string
}

func (k CounterKey) String() string {
	return k.Name + "{" + k.Labels + "}"
}

// NewMetricsChecker creates a new metrics checker
func NewMetricsChecker(config MetricsConfig) *MetricsChecker {
	return &MetricsChecker{
		client: &http.Client{
			Timeout: config.RequestTimeout,
		},
		config:       config,
		lastCounters: make(map[string]float64),
		lastAlert:    make(map[string]time.Time),
		lastStatus:   make(map[string]bool),
	}
}

// Check fetches metrics, calculates 5xx deltas, and returns a Result
func (m *MetricsChecker) Check(ctx context.Context) domain.Result {
	start := time.Now()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.config.URL, nil)
	if err != nil {
		return domain.Result{
			TargetName: "metrics-5xx",
			URL:        m.config.URL,
			Status:     domain.StatusDOWN,
			Error:      err.Error(),
			CheckedAt:  time.Now(),
			LatencyMS:  time.Since(start).Milliseconds(),
		}
	}

	resp, err := m.client.Do(req)
	latency := time.Since(start).Milliseconds()

	if err != nil {
		return domain.Result{
			TargetName: "metrics-5xx",
			URL:        m.config.URL,
			Status:     domain.StatusDOWN,
			Error:      err.Error(),
			CheckedAt:  time.Now(),
			LatencyMS:  latency,
		}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return domain.Result{
			TargetName: "metrics-5xx",
			URL:        m.config.URL,
			Status:     domain.StatusDOWN,
			StatusCode: resp.StatusCode,
			Error:      fmt.Sprintf("unexpected status code: %d", resp.StatusCode),
			CheckedAt:  time.Now(),
			LatencyMS:  latency,
		}
	}

	// Parse Prometheus text format
	counters, err := m.parsePrometheusMetrics(resp.Body)
	if err != nil {
		return domain.Result{
			TargetName: "metrics-5xx",
			URL:        m.config.URL,
			Status:     domain.StatusDOWN,
			Error:      fmt.Sprintf("failed to parse metrics: %v", err),
			CheckedAt:  time.Now(),
			LatencyMS:  latency,
		}
	}

	// Calculate 5xx totals and deltas
	_, delta5xx, counterDetails := m.calculate5xxDelta(counters)

	// Determine status based on thresholds
	status := domain.StatusUP
	var alertMsg string
	triggered := false

	key := "metrics-5xx"

	if m.config.ThresholdCount > 0 && delta5xx >= float64(m.config.ThresholdCount) {
		status = domain.StatusDOWN
		alertMsg = fmt.Sprintf("5xx error count delta: %.0f (threshold: %d)", delta5xx, m.config.ThresholdCount)
		triggered = true
	}

	// ThresholdPercent is reserved for future use (requires total request counter)
	_ = m.config.ThresholdPercent

	// Anti-spam / cooldown logic
	shouldAlert := false
	now := time.Now()

	if triggered {
		if lastAlert, exists := m.lastAlert[key]; exists {
			if now.Sub(lastAlert) < time.Duration(m.config.AlertCooldownSeconds)*time.Second {
				// In cooldown, don't alert again
				shouldAlert = false
			} else {
				shouldAlert = true
			}
		} else {
			shouldAlert = true
		}

		if shouldAlert {
			m.lastAlert[key] = now
			m.lastStatus[key] = true
		}
	} else if m.lastStatus[key] {
		// Recovery - was alerting, now normal
		status = domain.StatusUP
		alertMsg = fmt.Sprintf("5xx errors recovered: delta %.0f", delta5xx)
		shouldAlert = true
		m.lastStatus[key] = false
	}

	// Store delta for notifier
	result := domain.Result{
		TargetName: "metrics-5xx",
		URL:        m.config.URL,
		Status:     status,
		StatusCode: resp.StatusCode,
		LatencyMS:  latency,
		CheckedAt:  time.Now(),
	}

	// Attach metadata for notifier (using Error field for details when alerting)
	if triggered {
		result.Error = alertMsg
	} else if shouldAlert && alertMsg != "" {
		result.Error = alertMsg
	}

	// Store counter details in Error field for visibility (optional)
	if len(counterDetails) > 0 {
		if result.Error != "" {
			result.Error += "; "
		}
		result.Error += "Details: " + strings.Join(counterDetails, ", ")
	}

	return result
}

// parsePrometheusMetrics parses Prometheus text format and extracts counters
func (m *MetricsChecker) parsePrometheusMetrics(body io.Reader) (map[CounterKey]float64, error) {
	// Read body
	buf := make([]byte, 0, 64*1024)
	tmp := make([]byte, 4096)
	for {
		n, err := body.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
		}
		if err != nil {
			break
		}
	}

	counters := make(map[CounterKey]float64)
	lines := strings.Split(string(buf), "\n")

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		// Parse metric line: metric_name{labels} value timestamp
		// We only care about counter metrics with 5xx in name or labels
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}

		metricPart := parts[0]
		valueStr := parts[1]

		value, err := strconv.ParseFloat(valueStr, 64)
		if err != nil {
			continue
		}

		// Extract metric name and labels
		name, labels := m.parseMetricNameAndLabels(metricPart)

		// Check if this is a 5xx-related counter
		if m.is5xxCounter(name, labels) {
			counters[CounterKey{Name: name, Labels: labels}] = value
		}
	}

	return counters, nil
}

// parseMetricNameAndLabels extracts metric name and labels from Prometheus format
func (m *MetricsChecker) parseMetricNameAndLabels(metricPart string) (string, string) {
	// Format: metric_name{label1="value1",label2="value2"}
	idx := strings.Index(metricPart, "{")
	if idx == -1 {
		return metricPart, ""
	}
	name := metricPart[:idx]
	labels := metricPart[idx+1:]
	labels = strings.TrimSuffix(labels, "}")
	return name, labels
}

// is5xxCounter checks if a metric is a 5xx HTTP error counter
func (m *MetricsChecker) is5xxCounter(name, labels string) bool {
	// Common patterns for 5xx counters in reverse proxies (nginx, traefik, caddy, etc.)
	patterns := []string{
		"5xx",
		"500",
		"502",
		"503",
		"504",
		"http_response_status_code_total",
		"http_responses_total",
		"requests_total",
		"responses_total",
	}

	lowerName := strings.ToLower(name)
	lowerLabels := strings.ToLower(labels)

	for _, p := range patterns {
		if strings.Contains(lowerName, p) || strings.Contains(lowerLabels, p) {
			// Additional check: look for status code in labels
			if strings.Contains(lowerLabels, "5") && (strings.Contains(lowerLabels, "code") || strings.Contains(lowerLabels, "status")) {
				return true
			}
			// If metric name contains 5xx pattern, it's likely a 5xx counter
			if strings.Contains(lowerName, "5xx") || strings.Contains(lowerName, "500") || strings.Contains(lowerName, "502") || strings.Contains(lowerName, "503") || strings.Contains(lowerName, "504") {
				return true
			}
		}
	}

	return false
}

// calculate5xxDelta calculates total 5xx and delta since last check
func (m *MetricsChecker) calculate5xxDelta(current map[CounterKey]float64) (total, delta float64, details []string) {
	for key, currVal := range current {
		total += currVal

		lastVal, exists := m.lastCounters[key.String()]
		if exists {
			d := currVal - lastVal
			// Handle counter reset (e.g., service restart)
			if d < 0 {
				// Counter reset detected - treat as 0 delta for this counter
				// but update last value to current to avoid huge spike on next check
				d = 0
			}
			delta += d
			details = append(details, fmt.Sprintf("%s: curr=%.0f last=%.0f delta=%.0f", key.String(), currVal, lastVal, d))
		} else {
			// First time seeing this counter - no delta yet
			details = append(details, fmt.Sprintf("%s: curr=%.0f (first)", key.String(), currVal))
		}
		// Update last value
		m.lastCounters[key.String()] = currVal
	}

	return total, delta, details
}

// Notify sends alert via notifier if conditions are met
// This integrates with the existing Notifier interface
func (m *MetricsChecker) Notify(n notifier.Notifier, r domain.Result) {
	// The anti-spam logic is handled in Check()
	// We just forward to notifier if there's an alert-worthy result
	if r.Error != "" && (r.Status == domain.StatusDOWN || strings.Contains(r.Error, "recovered")) {
		n.Notify(r)
	}
}