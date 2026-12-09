> **Note:** This document describes the **current architecture (V1 + metrics)**.
> For the original V1 target architecture, see git history.

# Architecture — CloudMonitor

## 1. Overview

CloudMonitor is a long-running service that periodically checks a set of
HTTP targets, records the outcome of each check, and notifies a Telegram
chat when a target changes state (UP → DOWN or DOWN → UP).

It **optionally** monitors Prometheus `/metrics` endpoints (e.g., from a
reverse proxy like Nginx, Traefik, or Caddy) for 5xx error rates, alerting
when the error delta exceeds a configured threshold.

The system is intentionally small, dependency-light, and built on the Go
standard library wherever possible. It is designed to run as a single
process on a small VPS under systemd.

```text
                 cmd/monitor
                      │
                      │ wires dependencies
                      ▼
         ┌────────────┴────────────┐
         ▼                         ▼
┌─────────────────┐       ┌─────────────────┐
│   scheduler     │       │  metricsChecker │  (separate goroutine)
│  (HTTP targets) │       │  (Prometheus)   │
└────────┬────────┘       └────────┬────────┘
         │                         │
         │ produces domain.Result  │ produces domain.Result
         ▼                         ▼
 ┌────────────────────────────────────────┐
 │              onResult                  │
 │  • slog.Info                           │
 │  • storage.Save                        │
 │  • notifier.Notify (Telegram)          │
 └────────────────────────────────────────┘
```

## 2. Design Principles

1. **Single responsibility per package.** Each `internal/` package does one
   thing and exposes a small surface.

2. **Dependencies point inward.** All packages may depend on
   `internal/domain`; `domain` depends on nothing. `checker` does not import
   `storage`. `storage` does not import `checker`.

3. **Interfaces at the boundary.** `storage` and `notifier` are consumed
   through interfaces defined by the consumer, not by the implementation.
   This keeps the core testable and swappable.

4. **Standard library first.** `net/http`, `database/sql`, `log/slog`,
   `context`, `time`, and `os/signal` are preferred. Third-party code is used
   only where the standard library cannot reasonably do the job.

5. **Fail loud, exit clean.** Errors during startup cause a non-zero exit
   with a structured log line. Signals cause a graceful shutdown through
   `context`.

6. **No global state.** Every dependency is injected by `cmd/monitor`.

## 3. Component Responsibilities

| Package               | Responsibility                                                        | Depends on                                           |
| --------------------- | --------------------------------------------------------------------- | ---------------------------------------------------- |
| `cmd/monitor`         | Read config, wire dependencies, start scheduler + metrics, signals    | all internal packages                                |
| `internal/domain`     | Shared types: `Target`, `Result`, `Status`                            | nothing                                              |
| `internal/config`     | Load and validate `config.yaml`                                       | `gopkg.in/yaml.v3`, `domain`                         |
| `internal/checker`    | Perform HTTP checks in parallel, measure latency, produce `Result`    | `net/http`, `context`, `domain`                      |
| `internal/metrics`    | Fetch Prometheus `/metrics`, parse 5xx counters, compute deltas, alert | `net/http`, `context`, `domain`, `notifier`          |
| `internal/storage`    | Persist `Result` rows to SQLite, run migrations                       | `database/sql`, `modernc.org/sqlite`, `domain`       |
| `internal/notifier`   | Send Telegram messages on state transitions                           | Telegram Bot API, `domain`                           |
| `internal/scheduler`  | Trigger HTTP checks on a fixed interval, forward results              | `context`, `time`, `checker`, `domain`               |

## 4. Domain Model

```go
package domain

import "time"

type Status string

const (
    StatusUP   Status = "UP"
    StatusDOWN Status = "DOWN"
)

type Target struct {
    Name string
    URL  string
}

type Result struct {
    TargetName string
    URL        string
    Status     Status
    StatusCode int
    LatencyMS  int64
    Error      string
    CheckedAt  time.Time
}
```

All packages use these types. No package redefines them.

## 5. Interfaces

```go
// Consumed by cmd/monitor and scheduler.
type Store interface {
    Save(ctx context.Context, r domain.Result) error
    Close() error
}

// Consumed by cmd/monitor when forwarding results.
type Notifier interface {
    Notify(ctx context.Context, r domain.Result) error
}
```

Interfaces are declared where they are used, not where they are implemented.
This is the Go idiom.

## 6. Execution Flow

1. `cmd/monitor/main.go` starts.
2. `config.Load("config.yaml")` reads and parses the YAML file into
   `config.Config`.
3. `storage.New("cloudmonitor.db")` opens the SQLite database and runs migrations.
4. If `config.Telegram.Enabled` is true, `notifier.NewTelegram(...)` is
   created.
5. `checker.New(timeout)` is created with the configured request timeout.
6. `scheduler.New(checker, interval, targets, onResult)` is created.
   `onResult` is a closure defined in `main` that:

   * logs the result with `slog`;
   * persists it via `storage.Save`;
   * forwards it to the notifier if enabled.
7. `signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)`
   creates a context that is cancelled on shutdown.
8. `scheduler.Run(ctx)`:

   * runs one immediate check pass;
   * then loops on a `time.Ticker`;
   * exits when `ctx.Done()` fires.
9. On shutdown, `storage.Close()` is deferred and runs before process exit.

## 7. Storage Schema

SQLite file: `cloudmonitor.db`

```sql
CREATE TABLE IF NOT EXISTS checks (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    target_name  TEXT     NOT NULL,
    url          TEXT     NOT NULL,
    status       TEXT     NOT NULL,
    status_code  INTEGER,
    latency_ms   INTEGER,
    error        TEXT,
    checked_at   DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_checks_target_time
    ON checks (target_name, checked_at);
```

The index supports the most common query pattern: "last N checks for a
given target".

Migrations live in `migrations/001_init.sql` and are executed idempotently
at startup.

## 8. Configuration

File: `config.yaml`

```yaml
check_interval_seconds: 30
request_timeout_seconds: 5

telegram:
  enabled: true
  bot_token: "REPLACE_ME"
  chat_id: "REPLACE_ME"

# Optional: Prometheus metrics monitoring for 5xx error rates
metrics:
  enabled: false
  url: "http://localhost:9090/metrics"
  threshold_count: 10
  # threshold_percent: 5.0  # Reserved for future use
  alert_cooldown_seconds: 300

targets:
  - name: "Example"
    url: "https://example.com"
  - name: "Google"
    url: "https://google.com"
```

| Key | Description |
|-----|-------------|
| `check_interval_seconds` | Interval between check passes (both HTTP and metrics) |
| `request_timeout_seconds` | HTTP request timeout for both checkers |
| `telegram.enabled` | Enable Telegram notifications |
| `telegram.bot_token` | Bot token from BotFather |
| `telegram.chat_id` | Target chat ID for alerts |
| `metrics.enabled` | Enable Prometheus metrics monitoring |
| `metrics.url` | Prometheus `/metrics` endpoint URL |
| `metrics.threshold_count` | Alert when 5xx delta exceeds this count per interval |
| `metrics.threshold_percent` | Reserved for future percentage-based threshold |
| `metrics.alert_cooldown_seconds` | Minimum seconds between repeated alerts (anti-spam) |

A `config.example.yaml` is committed. The real `config.yaml` is gitignored.

## 9. Metrics Checker (`internal/metrics`)

The metrics checker is an optional component that fetches a Prometheus
`/metrics` endpoint, parses 5xx HTTP error counters, and alerts when the
delta exceeds a threshold.

### 9.1 Responsibilities

* Fetch metrics from configured URL on the same interval as HTTP checks
* Parse Prometheus text format, extracting counters matching 5xx patterns:
  - Metric names containing `5xx`, `500`, `502`, `503`, `504`
  - Labels containing `status="5xx"` or `code="500"` etc.
  - Common reverse-proxy metric names (`http_requests_total`, `nginx_http_requests_total`, etc.)
* Compute delta since last check for each counter, handling counter resets
  (service restarts) gracefully — negative deltas are treated as zero
* Sum deltas across all matched counters; if total ≥ `threshold_count`,
  emit a `DOWN` result with alert details
* Anti-spam: respect `alert_cooldown_seconds` between repeated alerts
* Recovery: when delta drops below threshold, emit a `UP` result with recovery message
* Reuse existing `domain.Result`, `Store`, and `Notifier` — no schema changes

### 9.2 Implementation Details

* Runs in a separate goroutine from `main.go`, sharing the same check interval
* Uses its own `http.Client` with the configured request timeout
* Maintains in-memory state: `lastCounters`, `lastAlert`, `lastStatus`
* Produces `domain.Result` with `TargetName="metrics-5xx"` and details in `Error` field
* Results flow through the same `onResult` callback: log → save → notify

### 9.3 Prometheus Parsing

The parser handles the standard Prometheus text format:
```
metric_name{label="value"} 123.45
```
- Ignores comment lines (`# HELP`, `# TYPE`) and empty lines
- Extracts metric name and labels from `metric_name{labels}`
- Parses the numeric value (counter)
- Filters for 5xx-related counters using heuristic patterns

### 9.4 Counter Reset Handling

When a monitored service restarts, its Prometheus counters reset to zero.
The delta calculation detects this (`current < last`) and treats the delta
as zero for that counter, updating the baseline to the new value. This
prevents massive false-positive spikes on restart.

## 11. Concurrency Model

* The scheduler runs one HTTP check pass at a time.
* Inside a pass, `checker.CheckAll` spawns one goroutine per target.
* Results are collected through a buffered channel sized to `len(targets)`,
  so no goroutine blocks waiting for a reader.
* Each goroutine uses the same `*http.Client`, which is safe for concurrent use.
* Every request carries the shutdown `context`, so a SIGTERM cancels
  in-flight requests instead of leaving them hanging until timeout.
* `http.Client.Timeout` is a second safety net for requests that ignore
  context cancellation.
* The metrics checker runs in its own goroutine on the same interval,
  using a separate `http.Client` and independent state.

## 12. Error Handling

* Errors during startup (config, DB, Telegram) → log and `os.Exit(1)`.
* Errors during a check (timeout, DNS, TLS) → captured in `Result.Error`,
  status set to `DOWN`, never crashes the process.
* Errors during persistence or notification → logged via `slog.Error`,
  the loop continues.
* No `panic` in production paths. Panics are reserved for programmer errors
  (invariants that should never break).

## 13. Observability

* Structured logging with `log/slog` (text handler to stdout).

* Every HTTP check emits one log line:

  `msg=check target=Example status=UP latency_ms=123 status_code=200`

* Every metrics check emits one log line:

  `msg=metrics check target=metrics-5xx status=UP latency_ms=45 status_code=200`

* Every state transition (HTTP or metrics) emits a log line and a Telegram message.

* No metrics endpoint (planned for V2, see `roadmap.md`).

## 15. Anti-Spam Alert Logic

### 15.1 HTTP Checks (Notifier)

The notifier keeps an in-memory map keyed by URL storing the last known
status. A message is sent only when the status differs from the last known
one. This prevents a target that is continuously DOWN from generating one
message per check cycle.

The map is process-local. On restart, the first check for each target will
always emit a notification, which is acceptable for V1.

### 15.2 Metrics Checks (MetricsChecker)

The metrics checker maintains its own anti-spam state keyed by `"metrics-5xx"`:

* **Cooldown**: Respects `metrics.alert_cooldown_seconds` between repeated alerts
* **State tracking**: Tracks whether currently in alerting or normal state
* **Recovery notification**: Sends a recovery message when 5xx delta drops below threshold
* **Process-local**: State resets on process restart (first check after restart will alert if threshold exceeded)

## 16. Testing Strategy

* **Unit tests** for `checker` using `httptest.NewServer` to simulate
  UP, DOWN, timeout, and slow responses.
* **Unit tests** for `metrics` using `httptest.NewServer` to simulate
  Prometheus metrics endpoints with various 5xx counter patterns,
  counter resets, threshold triggering, cooldown, and recovery.
* **Unit tests** for `storage` using an in-memory SQLite (`:memory:`)
  so no file is created during test runs.
* **Unit tests** for `notifier` with a fake `Notifier` implementation
  that records messages instead of sending them.
* **Scheduler tests** use a short interval (10ms) and assert results
  are forwarded.
* No integration tests. No mocks framework — hand-written fakes only.
* Target coverage: 70% on `internal/`.

## 17. Makefile Targets

| Target       | Action                                  |
| ------------ | --------------------------------------- |
| `make run`   | `go run ./cmd/monitor`                  |
| `make build` | `go build -o bin/monitor ./cmd/monitor` |
| `make test`  | `go test ./...`                         |
| `make lint`  | `golangci-lint run`                     |
| `make tidy`  | `go mod tidy`                           |
| `make clean` | `rm -rf bin/ cloudmonitor.db`           |

## 18. Technical Decisions

| Decision            | Choice                          | Reason                                                                           | Trade-off                                               |
| ------------------- | ------------------------------- | -------------------------------------------------------------------------------- | ------------------------------------------------------- |
| Language            | Go 1.22+                        | Native concurrency, single static binary, predictable deployment and performance | Smaller ecosystem, no REPL, more verbose error handling |
| HTTP layer          | `net/http` stdlib               | Learn the fundamentals, no framework lock-in                                     | More manual code than with a router                     |
| Database            | SQLite via `modernc.org/sqlite` | Zero CGO, single-file DB, trivial deploy                                         | Not suitable for multi-node deployments                 |
| DB access           | `database/sql`                  | Explicit SQL, no ORM magic                                                       | More boilerplate                                        |
| Config format       | YAML                            | Human-readable, widely understood                                                | Requires runtime validation                             |
| Logging             | `log/slog`                      | Stdlib, structured, no external dependency                                       | Fewer features than Zap or Zerolog                      |
| Alert channel       | Telegram Bot API                | Free, simple HTTP API, low latency                                               | External dependency, per-chat rate limits               |
| Scheduling          | `time.Ticker`                   | Stdlib, sufficient for a fixed interval                                          | No cron expressions in V1                               |
| Signal handling     | `signal.NotifyContext`          | Stdlib, integrates cleanly with `context`                                        | None                                                    |
| Process supervision | systemd                         | Native on Linux VPS, simple unit file                                            | Linux-only                                              |

## 16. Directory Layout

```text
cloudmonitor/
├── cmd/
│   └── monitor/
│       └── main.go
├── internal/
│   ├── domain/
│   │   └── result.go
│   ├── config/
│   │   └── config.go
│   ├── checker/
│   │   ├── checker.go
│   │   └── checker_test.go
│   ├── metrics/
│   │   ├── metrics.go
│   │   └── metrics_test.go
│   ├── storage/
│   │   ├── sqlite.go
│   │   ├── migrate.go
│   │   └── sqlite_test.go
│   ├── scheduler/
│   │   ├── scheduler.go
│   │   └── scheduler_test.go
│   └── notifier/
│       ├── notifier.go
│       └── telegram.go
├── migrations/
│   └── 001_init.sql
├── config.yaml
├── config.example.yaml
├── .gitignore
├── go.mod
├── go.sum
├── Makefile
├── docs/
│   ├── architecture.md
│   ├── scope.md
│   ├── roadmap.md
│   └── postmortem.md
└── README.md
```

## 20. Extension Points

* **Swap SQLite for Postgres.** Add `internal/storage/postgres.go`, keep
  the `Store` interface unchanged, choose the implementation in `main`.

* **Add a new alert channel.** Add `internal/notifier/slack.go` implementing
  `Notifier`. Fan out in `main` by wrapping multiple notifiers.

* **Add content checks.** Extend `checker.Check` to assert on response body
  or headers. Add fields to `domain.Result` as needed.

* **Add a web dashboard.** Create `cmd/api` that reads the same SQLite file
  or points to Postgres. The monitor process stays unchanged.

* **Distributed monitoring.** Replace the in-process scheduler with a queue
  such as Redis and run multiple workers.

* **Add new metrics sources.** Implement additional checkers (e.g., for
  different metric formats or sources) that produce `domain.Result` and
  wire them in `main` alongside the existing metrics checker.

## 21. Deployment

Target: single VPS (Debian 12 or Ubuntu 24.04).

Steps:

1. Build for Linux:

   ```bash
   GOOS=linux GOARCH=amd64 go build -o bin/monitor ./cmd/monitor
   ```

2. Copy the binary, `config.yaml`, and `migrations/` to:

   ```text
   /opt/cloudmonitor/
   ```

3. Create a systemd unit at:

   ```text
   /etc/systemd/system/cloudmonitor.service
   ```

   ```ini
   [Unit]
   Description=CloudMonitor
   After=network-online.target

   [Service]
   Type=simple
   WorkingDirectory=/opt/cloudmonitor
   ExecStart=/opt/cloudmonitor/bin/monitor
   Restart=on-failure
   RestartSec=5
   User=cloudmonitor

   [Install]
   WantedBy=multi-user.target
   ```

4. Enable and start the service:

   ```bash
   systemctl daemon-reload && systemctl enable --now cloudmonitor
   ```

5. Verify:

   ```bash
   journalctl -u cloudmonitor -f
   ```

## 22. Non-Goals

* Multi-tenant authentication and billing.
* Distributed monitoring across regions.
* Sub-second resolution.
* Alert escalation policies.
* Public status page.

These are explicitly out of scope for V1. See `scope.md`.

## 23. Runtime Requirements

* Linux (or any OS with a Go toolchain for local development).
* Go 1.22+ for building.
* ~1 vCPU and ~50 MB RAM for the running binary.
* A writable directory for `cloudmonitor.db` and `config.yaml`.
* Outbound HTTPS access to monitored targets and to `api.telegram.org`.
* Estimated cost on a small VPS: ~$5/month (Hetzner CX22, Fly.io free tier,
  or similar).