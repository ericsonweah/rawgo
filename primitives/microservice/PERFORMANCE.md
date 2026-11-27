# `rawgo-microservice` Performance & Benchmarks

Measured on `darwin/amd64` (`go1.27.3`, Intel Core i9-8950HK) with `GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0`:

```sh
cd primitives/microservice
GOWORK=off GOPROXY=off GOSUMDB=off CGO_ENABLED=0 go test -bench=. -benchmem ./...
```

| Benchmark | Iterations | Latency (`ns/op`) | Throughput | Bytes / Op (`B/op`) | Allocs / Op (`allocs/op`) |
| :--- | ---: | ---: | ---: | ---: | ---: |
| `BenchmarkCallLocalTyped-12` | 144,162 | `8,083 ns/op` | ~123,715 calls/sec | `1,869 B/op` | `24 allocs/op` |
| `BenchmarkPooledClientCallHTTP-12` | 5,174 | `218,577 ns/op` | ~4,575 HTTP RPCs/sec | `15,592 B/op` | `196 allocs/op` |
| `BenchmarkLoadBalancers/RoundRobin-12` | 18,846,110 | `73.48 ns/op` | ~13.6M selections/sec | `0 B/op` | `0 allocs/op` |
| `BenchmarkLoadBalancers/LeastLoaded-12` | 16,977,475 | `70.89 ns/op` | ~14.1M selections/sec | `0 B/op` | `0 allocs/op` |
| `BenchmarkLoadBalancers/Random-12` | 10,088,982 | `113.0 ns/op` | ~8.8M selections/sec | `0 B/op` | `0 allocs/op` |
| `BenchmarkEventBrokerPublishConsume-12` | 891,176 | `1,271 ns/op` | ~786,782 events/sec | `280 B/op` | `2 allocs/op` |
