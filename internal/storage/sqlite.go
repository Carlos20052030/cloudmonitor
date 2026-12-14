package storage

import (
	"context"
	"database/sql"
	"time"

	"github.com/Carlos20052030/cloudmonitor/internal/domain"

	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

func New(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}

	// Configure SQLite to prevent SQLITE_BUSY errors:
	// - PRAGMA journal_mode=WAL: Write-Ahead Logging for concurrent read/write
	// - PRAGMA busy_timeout=5000: Wait up to 5s when database is locked
	// - SetMaxOpenConns(1): Serialize writes in the same process
	_, err = db.Exec("PRAGMA journal_mode=WAL")
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	_, err = db.Exec("PRAGMA busy_timeout=5000")
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	db.SetMaxOpenConns(1)

	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, err
	}

	return &Store{db: db}, nil
}

func (s *Store) Save(ctx context.Context, r domain.Result) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO checks
			(target_name, url, status, status_code, latency_ms, error, checked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, r.TargetName, r.URL, r.Status, r.StatusCode, r.LatencyMS, r.Error, r.CheckedAt)
	return err
}

func (s *Store) Close() error {
	return s.db.Close()
}

// DeleteOlderThan deletes all check records older than the given cutoff time.
// It returns the number of rows deleted and any error encountered.
// The provided context.Context is respected for cancellation/deadlines.
func (s *Store) DeleteOlderThan(ctx context.Context, cutoff time.Time) (int64, error) {
	result, err := s.db.ExecContext(ctx, `
		DELETE FROM checks
		WHERE checked_at < ?
	`, cutoff)
	if err != nil {
		return 0, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	return rows, nil
}

// StatusUptime returns the last check record and the uptime percentage
// (percentage of UP checks) for the given target in the last 24 hours.
// The provided context.Context is respected for cancellation/deadlines.
func (s *Store) StatusUptime(ctx context.Context, targetName string) (string, int64, float64, error) {
	// Query the last (most recent) check for this target
	var status string
	var latencyMS int64
	err := s.db.QueryRowContext(ctx, `
		SELECT status, latency_ms
		FROM checks
		WHERE target_name = ?
		ORDER BY checked_at DESC
		LIMIT 1
	`, targetName).Scan(&status, &latencyMS)
	if err != nil {
		return "", 0, 0, err
	}

	// Calculate uptime: percentage of UP checks in the last 24 hours
	now := time.Now()
	twentyFourAgo := now.Add(-24 * time.Hour)

	var upCount, totalCount int
	err = s.db.QueryRowContext(ctx, `
		SELECT
			COUNT(CASE WHEN status = 'UP' THEN 1 END),
			COUNT(*)
		FROM checks
		WHERE target_name = ?
		  AND checked_at >= ?
`, targetName, twentyFourAgo).Scan(&upCount, &totalCount)
	if err != nil {
		return "", 0, 0, err
	}

	var uptimePercent float64
	if totalCount > 0 {
		uptimePercent = float64(upCount) / float64(totalCount) * 100
	}

	return status, latencyMS, uptimePercent, nil
}

type CheckRecord struct {
	ID         int64
	TargetName string
	URL        string
	Status     domain.Status
	StatusCode int
	LatencyMS  int64
	Error      string
	CheckedAt  time.Time
}

// RecentChecks returns the last n checks for a target, most recent first.
func (s *Store) RecentChecks(ctx context.Context, targetName string, n int) ([]CheckRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, target_name, url, status, status_code, latency_ms, error, checked_at
		FROM checks
		WHERE target_name = ?
		ORDER BY checked_at DESC
		LIMIT ?
	`, targetName, n)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []CheckRecord
	for rows.Next() {
		var r CheckRecord
		if err := rows.Scan(
			&r.ID, &r.TargetName, &r.URL, &r.Status,
			&r.StatusCode, &r.LatencyMS, &r.Error, &r.CheckedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}

	return out, rows.Err()
}
