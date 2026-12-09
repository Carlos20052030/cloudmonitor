# Roadmap — CloudMonitor

## Current Status: V1 Complete + Metrics Enhancement

The original V1 scope (4 weeks, 4 phases) has been completed. An enhancement
for Prometheus 5xx metrics monitoring has been added.

### V1 Phases (Completed)

| Phase | Goal | Status |
|-------|------|--------|
| 1 — Foundation | Parallel HTTP checks, config, domain types | ✅ Done |
| 2 — Persistence | SQLite storage, migrations, queries | ✅ Done |
| 3 — Automation & Alerts | Scheduler, graceful shutdown, Telegram notifier, anti-spam | ✅ Done |
| 4 — Production | Makefile, systemd deployment, 7-day stability | ✅ Done |

### Enhancement: Prometheus 5xx Metrics Monitoring (Completed)

| Task | Status |
|------|--------|
| `internal/metrics` package with `MetricsChecker` | ✅ Done |
| Prometheus text format parsing for 5xx counters | ✅ Done |
| Delta calculation with counter reset handling | ✅ Done |
| Threshold-based alerting with cooldown | ✅ Done |
| Recovery notifications | ✅ Done |
| Unit tests (12 tests) | ✅ Done |
| Integration in `main.go` (separate goroutine) | ✅ Done |
| Config schema update (`metrics` section) | ✅ Done |
| Documentation updates | ✅ Done |

## Post-V1 / Future Backlog

- Web dashboard (`cmd/api` reading the same database)
- Additional alert channels: Slack, Discord, SMS, WhatsApp
- Content checks: assert on response body or headers
- Multi-user support with authentication and plans
- Distributed monitoring across regions
- Public status page
- Metrics endpoint (Prometheus) and Grafana dashboards
- Cron expressions instead of a fixed interval
- Percentage-based 5xx threshold (`threshold_percent`)
- TLS certificate expiration checks
- DNS resolution checks

## Milestones Achieved

| Milestone | Achieved | What it proves |
| --------- | -------- | -------------- |
| M1 | ✅ | Parallel checks work, tests pass |
| M2 | ✅ | Data is persisted and queryable |
| M3 | ✅ | The service runs unattended and notifies correctly |
| M4 | ✅ | The service survives in production for 7 days |
| M5 (Metrics) | ✅ | 5xx error rate monitoring with alerting and recovery |

## Risks (Historical)

| Risk | Mitigation |
| ---- | ---------- |
| Stuck on goroutines or channels | Re-read Go concurrency basics, use a buffered channel, ask for help after 2 hours |
| Cannot deploy to a VPS | Fall back to Fly.io or a free tier host |
| Losing time polishing a dashboard that is out of scope | Dashboard is a non-goal for V1. Stop and return to the plan. |
| Losing motivation mid-project | One commit per day, even if it is a comment fix |
| Telegram bot token leaking in the repo | Keep `config.yaml` in `.gitignore` from day 1 |
| Overengineering storage before it is needed | Ship SQLite first; Postgres is a V2 concern |