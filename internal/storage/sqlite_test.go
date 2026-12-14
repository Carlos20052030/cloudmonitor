package storage

import (
	"context"
	"testing"
	"time"

	"github.com/Carlos20052030/cloudmonitor/internal/domain"
)

func TestSave(t *testing.T) {
	s, err := New(":memory:")
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer func() { _ = s.Close() }()

	r := domain.Result{
		TargetName: "example",
		URL:        "https://example.com",
		Status:     domain.StatusUP,
		StatusCode: 200,
		LatencyMS:  42,
		CheckedAt:  time.Now(),
	}

	if err := s.Save(context.Background(), r); err != nil {
		t.Fatalf("failed to save: %v", err)
	}

	var count int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM checks").Scan(&count); err != nil {
		t.Fatalf("failed to query: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 row, got %d", count)
	}
}

func TestSave_DOWN(t *testing.T) {
	s, err := New(":memory:")
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer func() { _ = s.Close() }()

	r := domain.Result{
		TargetName: "broken",
		URL:        "https://broken.invalid",
		Status:     domain.StatusDOWN,
		StatusCode: 0,
		Error:      "connection refused",
		CheckedAt:  time.Now(),
	}

	if err := s.Save(context.Background(), r); err != nil {
		t.Fatalf("failed to save: %v", err)
	}

	var status, errMsg string
	if err := s.db.QueryRow("SELECT status, error FROM checks LIMIT 1").Scan(&status, &errMsg); err != nil {
		t.Fatalf("failed to query: %v", err)
	}
	if status != "DOWN" {
		t.Fatalf("expected DOWN, got %s", status)
	}
	if errMsg != "connection refused" {
		t.Fatalf("expected error preserved, got %q", errMsg)
	}
}

func TestRecentChecks(t *testing.T) {
	s, err := New(":memory:")
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer func() { _ = s.Close() }()

	now := time.Now()
	for i := 0; i < 5; i++ {
		r := domain.Result{
			TargetName: "example",
			URL:        "https://example.com",
			Status:     domain.StatusUP,
			StatusCode: 200,
			LatencyMS:  int64(i * 10),
			CheckedAt:  now.Add(time.Duration(i) * time.Second),
		}
		if err := s.Save(context.Background(), r); err != nil {
			t.Fatalf("failed to save: %v", err)
		}
	}

	got, err := s.RecentChecks(context.Background(), "example", 3)
	if err != nil {
		t.Fatalf("failed to query: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 records, got %d", len(got))
	}
	// Most recent first: latencies should be 40, 30, 20
	if got[0].LatencyMS != 40 {
		t.Fatalf("expected first latency 40, got %d", got[0].LatencyMS)
	}
	if got[2].LatencyMS != 20 {
		t.Fatalf("expected third latency 20, got %d", got[2].LatencyMS)
	}
}

func TestStatusUptime_LastCheckAndUptime(t *testing.T) {
	s, err := New(":memory:")
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer func() { _ = s.Close() }()

	now := time.Now()

	// Save 3 UP checks and 1 DOWN check within the last 24h
	for i, status := range []domain.Status{domain.StatusUP, domain.StatusUP, domain.StatusUP, domain.StatusDOWN} {
		r := domain.Result{
			TargetName: "example",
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

	lastStatus, lastLatencyMS, uptime, err := s.StatusUptime(context.Background(), "example")
	if err != nil {
		t.Fatalf("failed to query status uptime: %v", err)
	}

	// Check that we got the last (most recent) check - it should be the DOWN one since it was saved last
	if lastStatus != "DOWN" {
		t.Fatalf("expected last status DOWN, got '%s'", lastStatus)
	}
	if lastLatencyMS != 50 {
		t.Fatalf("expected last latency 50, got %d", lastLatencyMS)
	}

	// Uptime should be 75% (3 UP out of 4 total checks in last 24h)
	expectedUptime := 75.0
	if uptime != expectedUptime {
		t.Fatalf("expected uptime %.1f%%, got %.1f%%", expectedUptime, uptime)
	}
}

func TestStatusUptime_NoChecksIn24h(t *testing.T) {
	s, err := New(":memory:")
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer func() { _ = s.Close() }()

	// Save checks older than 24h
	now := time.Now()
	oldCheck := now.Add(-48 * time.Hour)
	r := domain.Result{
		TargetName: "old-target",
		URL:        "https://old-example.com",
		Status:     domain.StatusUP,
		StatusCode: 200,
		LatencyMS:  30,
		CheckedAt:  oldCheck,
	}
	if err := s.Save(context.Background(), r); err != nil {
		t.Fatalf("failed to save: %v", err)
	}

	lastStatus, _, uptime, err := s.StatusUptime(context.Background(), "old-target")
	if err != nil {
		t.Fatalf("failed to query status uptime: %v", err)
	}

	// No checks in the last 24h: uptime should be 0
	if uptime != 0 {
		t.Fatalf("expected uptime 0%% when no checks in last 24h, got %.1f%%", uptime)
	}
	// Last check should still be returned - status should be UP since that's the only check
	if lastStatus != "UP" {
		t.Fatalf("expected last status UP, got '%s'", lastStatus)
	}
}

func TestDeleteOlderThan(t *testing.T) {
	s, err := New(":memory:")
	if err != nil {
		t.Fatalf("failed to open store: %v", err)
	}
	defer func() { _ = s.Close() }()

	now := time.Now()
	oldCheck := now.Add(-48 * time.Hour)
	recentCheck := now.Add(-1 * time.Hour)

	r1 := domain.Result{
		TargetName: "old-target",
		URL:        "https://old-example.com",
		Status:     domain.StatusUP,
		StatusCode: 200,
		LatencyMS:  30,
		CheckedAt:  oldCheck,
	}
	r2 := domain.Result{
		TargetName: "recent-target",
		URL:        "https://recent-example.com",
		Status:     domain.StatusDOWN,
		StatusCode: 500,
		LatencyMS:  100,
		CheckedAt:  recentCheck,
	}

	if err := s.Save(context.Background(), r1); err != nil {
		t.Fatalf("failed to save old check: %v", err)
	}
	if err := s.Save(context.Background(), r2); err != nil {
		t.Fatalf("failed to save recent check: %v", err)
	}

	// Delete records older than 24h ago (recentCheck is 1h old, oldCheck is 48h old)
	// cutoff at 24h should delete only the old one
	cutoff := now.Add(-24 * time.Hour)
	deleted, err := s.DeleteOlderThan(context.Background(), cutoff)
	if err != nil {
		t.Fatalf("DeleteOlderThan returned error: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("expected 1 row deleted, got %d", deleted)
	}

	// Verify the recent check still exists
	_, _, uptime, err := s.StatusUptime(context.Background(), "recent-target")
	if err != nil {
		t.Fatalf("failed to query status uptime after delete: %v", err)
	}
	if uptime != 0 {
		t.Fatalf("expected uptime 0%% before any recent checks are deleted, got %.1f%%", uptime)
	}

	// Verify the recent check's data is preserved after deletion
	lastStatus, lastLatencyMS, _, err := s.StatusUptime(context.Background(), "recent-target")
	if err != nil {
		t.Fatalf("failed to query recent check status after delete: %v", err)
	}
	if lastStatus != "DOWN" {
		t.Fatalf("expected recent check status DOWN, got '%s'", lastStatus)
	}
	if lastLatencyMS != 100 {
		t.Fatalf("expected recent check latency 100ms, got %d", lastLatencyMS)
	}
}
