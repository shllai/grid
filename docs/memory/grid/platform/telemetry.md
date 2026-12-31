---
type: memory
description: "Connection-kind observations, release stamps, notice and preference gates, shared toolkit uploads and compatibility identifiers."
---
# Telemetry gates and sender

**Domain**: grid/platform

## Observation and transmission

`internal/telemetry/recorder.go` tracks connection counts and the client kinds observed in a UTC day. Recording requires a successfully read, enabled preference. The sender also applies the machine-wide telemetry switch and excludes observations from periods when that switch was off or uncertain.

`internal/telemetry/sender.go` supplies data to the shared shll sender, which owns the installation ID, daily state and collector contract. The current allowlisted tool identifier in this package is literally `hexokit`. This is a protocol value even in the Grid source tree. Check the shared sender's supported identifiers before changing it.

The release stamp controls whether a build can send. Local build version strings alone cannot open the gate. For the daemon's own ping the sender checks the notice's first shown time plus the shared grace period, the switches and pending client kinds. It debounces nearby connections for one minute and checks UTC rollover, notice eligibility and retry deadlines on a minute tick.

## Other tools' recorded uses

The daemon can also flush uses already recorded by other toolkit commands. That path checks the release stamp and local preference, and each record has its own shared contract checks. It can run without an active Grid viewer. A bounded flush context and the switch lock coordinate with preference changes so a successful switch-off cannot race an in-flight upload. Sender and flush coverage lives in `internal/telemetry/sender_test.go` and `flush_test.go`.
