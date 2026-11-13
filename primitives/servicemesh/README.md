# `primitives/servicemesh` — Zero-Dependency Service Mesh Sidecar, xDS-Style Control Plane & Adaptive P2C/EWMA L7 Load Balancer

`github.com/ericsonweah/rawgo/primitives/servicemesh` provides a pure-Go service mesh control plane and sidecar data plane with zero third-party dependencies:

- **xDS-Style Versioned Control Plane & Sidecar ACK/NACK Protocol**: Publishes monotonic `ResourceSnapshot` bundles (`RouteSpec`, `ClusterSpec`, `EndpointSpec`); sidecars validate snapshots atomically and emit `ACK` (activating the new snapshot) or `NACK` (retaining the last-known-good configuration on validation errors such as dangling cluster references or invalid route weights).
- **Peak-EWMA Latency Scoring & Power-of-Two-Choices (P2C) Load Balancing**: Tracks exponentially weighted moving average (`EWMA`) latency and active in-flight load per endpoint, picking the lower-cost candidate via P2C.
- **Outlier Detection & Automatic Endpoint Ejection**: Passively monitors consecutive 5xx failures and ejects degraded endpoints for an exponentially scaled backoff window (`BaseEjectionTime * EjectionCount`), automatically recovering them once the window elapses.
- **L7 Traffic Splitting, Retries & Shadow Traffic Mirroring**: Supports header/path route matching, weighted multi-cluster traffic splits, and asynchronous fire-and-forget shadow traffic mirroring (`MirrorCluster`).
