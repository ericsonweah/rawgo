# `primitives/geo` — Zero-Dependency Geospatial & R-Tree Proximity Engine

`github.com/ericsonweah/rawgo/primitives/geo` provides a 100% zero-third-party-dependency geospatial indexing, geodesic math, 2D R-Tree proximity search, and real-time geofencing engine using only the Go standard library:

- **Geodesic Distance & Navigation**: Haversine great-circle distance, WGS-84 Vincenty ellipsoidal inverse distance & bearings, initial bearing, and destination point projection.
- **Geohash & S2-Style 64-Bit Hilbert Cell Indexing**: Base-32 Geohash encode/decode/neighbors/radius cover and 64-bit cube-sphere Hilbert curve `CellID` hierarchy (`PointToCellID`, `CellIDToPoint`, `Parent`, `Level`, `RangeMin`, `RangeMax`).
- **2D R-Tree Spatial Tree & Polygon Containment**: Bounding-box (`SearchBBox`), radius (`SearchRadius`), k-nearest (`KNearest`), and ray-casting polygon containment (`SearchPolygon` with interior hole exclusions).
- **Real-Time Geofence Enter/Exit Engine**: Evaluates circular, bounding-box, and polygonal geofences on position updates and emits `enter`, `exit`, and `dwell` transitions.
