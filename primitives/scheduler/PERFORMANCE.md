# Performance Report — `rawgo-scheduler`

## 1. Benchmark Environment & Reproducible Command

- **Host OS / Arch**: `Darwin x86_64` (macOS)
- **CPU**: `Intel(R) Core(TM) i9-8950HK CPU @ 2.90GHz` (`12` logical cores)
- **Go Toolchain**: `go1.27.3 darwin/amd64`
- **Command**:
  ```sh
  cd primitives/scheduler
  GOWORK=off GOPROXY=off GOTOOLCHAIN=local go test -bench=. -benchmem ./...
  ```

## 2. Measured Results

| Benchmark | Iterations | Latency (`ns/op`) | Bytes (`B/op`) | Allocations (`allocs/op`) | Workload Description |
|---|---:|---:|---:|---:|---|
| `BenchmarkCronNextUTC-12` | `1,333,599` | `949.3 ns/op` | `0 B/op` | `0 allocs/op` | 5-field business-hours cron evaluation (`*/15 9-17 * * MON-FRI`) in UTC |
| `BenchmarkCronNextTimezoneDST-12` | `58,377` | `23,241 ns/op` | `0 B/op` | `0 allocs/op` | Cron evaluation across `America/New_York` 2026-03-08 DST spring-forward boundary |
| `BenchmarkSchedulerTickLargePopulation1000Schedules-12` | `27,199` | `43,749 ns/op` | `0 B/op` | `0 allocs/op` | Tick evaluation across `1,000` active schedules (`~43.7 ns/schedule`, zero heap allocations) |
| `BenchmarkSchedulerDueBurst100Schedules-12` | `1,196` | `1,036,827 ns/op` | `315,110 B/op` | `2,877 allocs/op` | Synchronous due-burst execution of `100` due schedules (`~10.3 µs/occurrence`) |
| `BenchmarkSchedulerMisfireCatchUp-12` | `42,319` | `35,592 ns/op` | `17,219 B/op` | `148 allocs/op` | Overdue 10-slot misfire evaluation + bounded 5-occurrence `MisfireCatchUp` replay |

## 3. Bottleneck Optimizations Applied

1. **Zero-Allocation DST Spring-Forward Gap Inspection (`cron.go`)**: Replaced `time.FixedZone("gap", prevOff)` allocation in `matchesSkippedGap` with a zero-allocation `time.UTC` synthetic wall-clock timeline, eliminating all heap allocations (`0 B/op`, `0 allocs/op`) during DST transition evaluation.
2. **Zero-Allocation Non-Due Tick Scanning (`scheduler.go`)**: `Scheduler.Tick` checks `nowUTC.Before(st.nextRunAt)` before materializing or sorting schedule slices, reducing 1,000-schedule non-due tick latency from `206.5 µs` (`16,386 B/op`) to `43.7 µs` (`0 B/op`, `0 allocs/op`).
3. **$O(1)$ Elapsed-Time Misfire Fast-Forward (`scheduler.go`)**: Fixed-rate overdue slot enumeration computes `totalSteps := int64(nowUTC.Sub(firstNominal)/interval) + 1` in $O(1)$ integer arithmetic rather(than stepping in a loop, preventing CPU spikes after multi-day downtime.
