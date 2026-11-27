# `examples/pm-showcase` — Standalone `rawgo-pm` Process Supervision Showcase

This example demonstrates consuming `github.com/ericsonweah/rawgo/primitives/pm` directly in a standard Go application without the RawGo MVC framework.

## Capabilities Demonstrated

1. **Multi-Wave Topological Dependency DAG**:
   - Wave 1: `schema-migrate` (`ModeOneshot`) runs database setup and exits `0`.
   - Wave 2: `cache-node` (`ModeService`, `DependsOn: ["schema-migrate"]`) starts and passes a file readiness probe.
   - Wave 3: `api-worker` (`ModeService`, `DependsOn: ["cache-node"]`, `Instances: 2`) starts 2 worker instances (`api-worker#0`, `api-worker#1`).
2. **Dynamic Scaling & Zero-Downtime Rolling Restart**:
   - Scales `api-worker` from 2 to 3 instances (`Scale`), then performs a `RollingRestart` across all instances.
3. **Live Signal Reload (`SIGHUP`)**:
   - Sends `Reload("cache-node")` without restarting the process.
4. **Authenticated Local Control Plane**:
   - Starts `pm.ControlServer` with Bearer token authentication and queries process statuses (with automatic secret redaction) and metrics via `pm.ControlClient`.

## Running & Testing

```bash
cd examples/pm-showcase
GOWORK=off GOPROXY=off go test -race -v ./...
GOWORK=off GOPROXY=off go run .
```
