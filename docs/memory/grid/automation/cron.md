---
type: memory
description: "Cron intent and delivery files, continuous server locking, schedule evaluation, work targeting and client routes."
---
# Cron scheduling

**Domain**: grid/automation

## Persistent files

`internal/cron/dir.go` resolves the state home's `cron/` directory (0700) and validates server slugs before constructing filenames. Files are private (0600). Each server has separate inputs and delivery evidence.

| Suffix | Meaning |
|---|---|
| `.yaml` | Entry definitions and scheduling intent. |
| `.events` and `.events.lock` | Durable pending events with serialized appends and trims. |
| `.log` | Delivery outcomes. |
| `.cursor.yaml` | Reconstructible wake-event cursor. |
| `.wake` | Pending trigger consumed by a sweep. |

`cron.AcquireProcessOwner` holds both the tick lock at `cron/.lock` and the directory inode lock for entry writes. In-process serialization coordinates server mutations and evaluation. An overlapping tick that cannot take ownership returns a held result. `ProbeLocks` checks ownership without writing. Starting a second scheduler would duplicate delivery.

## Evaluating and delivering

`schema.go` defines `every`, `backoff`, `cron` and `once` schedules. Runtime facts such as the most recent delivery, next fire and backoff rung derive from observations and logs. A one-shot can fire from a timer or event. Role, session and pane targets resolve using current facts. Agent-state changes and completed plans can wake event-driven entries.

`Tick` evaluates due entries and applies target rate limits. `EngineDeliverer` uses the shared [injection engine](/grid/automation/agent-messaging.md) with a cron-specific tmux paste buffer. Busy or blocked delivery follows the entry's skip or bounded hold policy. The server runtime supplies session respawn handling. An `operator-loop` entry invokes a Go loop runner directly. The [host loop](/grid/automation/operator.md) also has its own deterministic wake path.

## Client boundary

`grid cron list` reads `GET /api/cron`. Add, edit, remove, mute, pin and tick use POST actions under `/api/cron/` through `internal/gridclient`. Add maps to `create` and rm to `delete`. An edit patches only supplied fields. A timed mute uses a lease. `grid cron tick` requests a serialized sweep from the owning service.
