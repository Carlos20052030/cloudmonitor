# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

Nothing yet.

## [1.1.0] - 2026-12-09

### Added

- **Prometheus 5xx Metrics Monitoring** (optional): New `internal/metrics` package with `MetricsChecker` to fetch and parse `/metrics` endpoints for 5xx HTTP error rates.
- Configuration schema extension: `metrics` section in `config.yaml`/`config.example.yaml` with `enabled`, `url`, `threshold_count`, `threshold_percent` (reserved), and `alert_cooldown_seconds`.
- Counter reset handling: detects service restarts (counter resets to zero) and treats negative deltas as zero to prevent false-positive alert spikes.
- Threshold-based alerting: triggers `DOWN` when 5xx delta exceeds `threshold_count` per interval.
- Anti-spam cooldown: respects `alert_cooldown_seconds` between repeated alerts.
- Recovery notifications: emits `UP` with recovery message when 5xx delta drops below threshold.
- Integration in `main.go`: metrics checker runs in a separate goroutine on the same interval, reusing existing `domain.Result`, `Store`, and `Notifier` — no schema changes.
- 12 unit tests for `internal/metrics` covering Prometheus parsing, delta calculation, counter resets, threshold triggering, cooldown, recovery, and error handling.
- Documentation updates: `README.md`, `docs/architecture.md`, `docs/deployment.md`, `docs/scope.md`, `docs/roadmap.md`, `docs/postmortem.md`.

### Changed

- `README.md`: Added metrics feature to features list, updated config examples, added `internal/metrics` to project layout.
- `docs/architecture.md`: Added metrics checker to architecture diagram, component responsibilities, configuration reference, new sections for metrics implementation, concurrency model, observability, anti-spam, testing strategy, directory layout, and extension points.
- `docs/deployment.md`: Added example config with metrics monitoring.
- `docs/scope.md`: Added metrics enhancement section under "In Scope (V1 + Enhancements)".
- `docs/roadmap.md`: Updated to show V1 phases completed and metrics enhancement delivered.
- `docs/postmortem.md`: Added addendum documenting the metrics enhancement.

## [1.0.0] - 2026-10-04

First stable release of CloudMonitor V1.

### Added

- Parallel HTTP checks using goroutines and a buffered channel.
- YAML configuration for interval, timeout, Telegram, and targets.
- UP/DOWN classification based on HTTP status code (2xx = UP).
- Latency measurement per check, in milliseconds.
- SQLite persistence for every check result, with an index on
  `(target_name, checked_at)`.
- `RecentChecks` query to retrieve the last N checks for a given target.
- Telegram notifier with anti-spam: one message per state transition.
- Scheduler with `time.Ticker` running one check pass at a fixed interval.
- Graceful shutdown on SIGINT and SIGTERM via `signal.NotifyContext`.
- Structured logging with `log/slog`.
- `//go:embed` for the SQL schema, so the binary is self-contained.
- Unit tests for `checker`, `storage`, `notifier`, and `scheduler`.
- `Makefile` with `run`, `build`, `test`, `lint`, `tidy`, and `clean`.
- `README.md` with badges, demo GIF, quick start, and Telegram setup.
- `LICENSE` (MIT).
- Project documentation: `scope.md`, `architecture.md`, `roadmap.md`,
  `postmortem.md`.

### Notes

- The VPS deployment (systemd unit) is documented in `architecture.md`
  but not yet executed. It is the only remaining item of the original
  roadmap.