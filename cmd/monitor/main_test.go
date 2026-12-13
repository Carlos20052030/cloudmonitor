package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Carlos20052030/cloudmonitor/internal/domain"
	"github.com/Carlos20052030/cloudmonitor/internal/storage"
)

// statusHandlerForTest is a testable version of the /status handler.
// It accepts targets and a store, allowing us to test different DB states.
func statusHandlerForTest(targets []domain.Target, s *storage.Store) http.HandlerFunc {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			w.Write([]byte(`{"error":"method not allowed, use GET"}`))
			return
		}

		switch r.URL.Path {
		case "/status":
			services := make(map[string]map[string]interface{})
			for _, t := range targets {
				lastStatus, lastLatencyMS, uptime, err := s.StatusUptime(r.Context(), t.Name)
				if err != nil {
					if !errors.Is(err, sql.ErrNoRows) {
						continue
					}
					// Target has no checks yet; use safe default/zero values
					lastStatus = ""
					lastLatencyMS = 0
					uptime = 0
				}
				services[t.Name] = map[string]interface{}{
					"last_status":    lastStatus,
					"last_latency_ms": lastLatencyMS,
					"uptime_24h_percent": uptime,
				}
			}

			resp := map[string]interface{}{
				"timestamp": time.Now().Format(time.RFC3339),
				"services":  services,
			}
			data, _ := json.Marshal(resp)

			w.WriteHeader(http.StatusOK)
			w.Write(data)

		default:
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"error":"not found"}`))
		}
	})
}

func TestStatusHandler_WithChecks(t *testing.T) {
	s, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer s.Close()

	now := time.Now()

	// Save 3 UP checks and 1 DOWN check for "example-target"
	for i, status := range []domain.Status{domain.StatusUP, domain.StatusUP, domain.StatusUP, domain.StatusDOWN} {
		r := domain.Result{
			TargetName: "example-target",
			URL:        "https://example.com",
			Status:     status,
			StatusCode: 200,
			LatencyMS:  50,
			Error:      "",
			CheckedAt:  now.Add(time.Duration(i) * time.Second),
		}
		if err := s.Save(context.Background(), r); err != nil {
			t.Fatalf("failed to save: %v", err)
		}
	}

	targets := []domain.Target{
		{Name: "example-target", URL: "https://example.com"},
		{Name: "brand-new-target", URL: "https://new.com"},
	}

	h := statusHandlerForTest(targets, s)
	srv := httptest.NewServer(h)
	defer srv.Close()

	resp := httptest.NewRequest(http.MethodGet, srv.URL+"/status", nil)
	w := httptest.NewRecorder()
	h(w, resp)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", w.Code)
	}

	var body map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}

	services, ok := body["services"].(map[string]interface{})
	if !ok {
		t.Fatal("expected 'services' in response")
	}

	// "example-target" should have data from the checks
	exTargetInterface, ok := services["example-target"]
	if !ok {
		t.Fatal("expected 'example-target' in services")
	}
	exTarget, ok := exTargetInterface.(map[string]interface{})
	if !ok {
		t.Fatal("expected 'example-target' to be a map")
	}
	// last_status should be "DOWN" (most recent check)
	if lastSt, ok := exTarget["last_status"].(string); !ok || lastSt != "DOWN" {
		t.Fatalf("expected last_status DOWN for example-target")
	}
	// uptime should be 75% (3 UP out of 4 total)
	if uptime, ok := exTarget["uptime_24h_percent"].(float64); !ok || uptime != 75.0 {
		t.Fatalf("expected uptime 75 percent for example-target")
	}

	// "brand-new-target" has no checks, should have zero values
	bnTargetInterface, ok := services["brand-new-target"]
	if !ok {
		t.Fatal("expected 'brand-new-target' in services")
	}
	bnTarget, ok := bnTargetInterface.(map[string]interface{})
	if !ok {
		t.Fatal("expected 'brand-new-target' to be a map")
	}
	if lastSt, ok := bnTarget["last_status"].(string); !ok || lastSt != "" {
		t.Fatalf("expected empty last_status for brand-new-target, got %v", lastSt)
	}
	if lat, ok := bnTarget["last_latency_ms"].(float64); !ok || lat != 0 {
		t.Fatalf("expected 0 last_latency_ms for brand-new-target, got %v", lat)
	}
	if uptime, ok := bnTarget["uptime_24h_percent"].(float64); !ok || uptime != 0 {
		t.Fatalf("expected 0 uptime_24h_percent for brand-new-target, got %v", uptime)
	}
}

func TestStatusHandler_NoChecksInLast24h(t *testing.T) {
	s, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer s.Close()

	now := time.Now()

// Save a check that's older than 24h - it should still appear as the "last check"
// but uptime should be 0 since no checks in last 24h
	oldCheck := now.Add(-48 * time.Hour)
	r := domain.Result{
		TargetName: "old-target",
		URL:        "https://old-example.com",
		Status:     domain.StatusUP,
		StatusCode: 200,
		LatencyMS:  30,
		Error:      "",
		CheckedAt:  oldCheck,
	}
	if err := s.Save(context.Background(), r); err != nil {
		t.Fatalf("failed to save: %v", err)
	}

	targets := []domain.Target{
		{Name: "old-target", URL: "https://old-example.com"},
		{Name: "brand-new-target", URL: "https://new.com"},
	}

	h := statusHandlerForTest(targets, s)
	srv := httptest.NewServer(h)
	defer srv.Close()

	resp := httptest.NewRequest(http.MethodGet, srv.URL+"/status", nil)
	w := httptest.NewRecorder()
	h(w, resp)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", w.Code)
	}

	var body map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}

	services, ok := body["services"].(map[string]interface{})
	if !ok {
		t.Fatal("expected 'services' in response")
	}

	// "old-target" has a check older than 24h
	// last_status should be UP (the only check ever), uptime should be 0
	otInterface, ok := services["old-target"]
	if !ok {
		t.Fatal("expected 'old-target' in services")
	}
	ot, ok := otInterface.(map[string]interface{})
	if !ok {
		t.Fatal("expected 'old-target' to be a map")
	}
	if lastSt, ok := ot["last_status"].(string); !ok || lastSt != "UP" {
		t.Fatalf("expected last_status UP for old-target")
	}
	if uptime, ok := ot["uptime_24h_percent"].(float64); !ok || uptime != 0 {
		t.Fatalf("expected uptime 0 percent for old-target (no checks in last 24h)")
	}

	// "brand-new-target" has never been checked
	bnInterface, ok := services["brand-new-target"]
	if !ok {
		t.Fatal("expected 'brand-new-target' in services")
	}
	bn, ok := bnInterface.(map[string]interface{})
	if !ok {
		t.Fatal("expected 'brand-new-target' to be a map")
	}
	if lastSt, ok := bn["last_status"].(string); !ok || lastSt != "" {
		t.Fatalf("expected empty last_status for brand-new-target, got %v", lastSt)
	}
}

func TestStatusHandler_NonGETMethod(t *testing.T) {
	s, err := storage.New(":memory:")
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer s.Close()

	targets := []domain.Target{
		{Name: "test", URL: "https://example.com"},
	}

	h := statusHandlerForTest(targets, s)

	// Test POST method
	postReq := httptest.NewRequest(http.MethodPost, "/status", nil)
	w := httptest.NewRecorder()
	h(w, postReq)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected status 405 for POST, got %d", w.Code)
	}

	var body map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to parse response: %v", err)
	}
	if _, ok := body["error"]; !ok {
		t.Fatal("expected 'error' key in 405 response")
	}

	// Test PUT method
	putReq := httptest.NewRequest(http.MethodPut, "/status", nil)
	w = httptest.NewRecorder()
	h(w, putReq)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected status 405 for PUT, got %d", w.Code)
	}
}