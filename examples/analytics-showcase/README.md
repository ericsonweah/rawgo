# RawGo Standalone Analytics Showcase (`examples/analytics-showcase`)

Demonstrates consuming `github.com/ericsonweah/rawgo/primitives/analytics` directly with the Go standard library `net/http` — with zero MVC bootstrap or third-party dependencies.

## Endpoints

- `GET /stats`: Returns columnar table & materialized rollup statistics (`EngineStats`).
- `POST /ingest`: Applies a `CDCEvent` or batch of rows to the columnar engine.
- `POST /query`: Executes a vectorized OLAP query, time-series bucketing, or window function query (`QueryRequest`).
- `POST /rollup/query`: Queries the pre-aggregated `revenue_by_region_hour` materialized rollup cube.
