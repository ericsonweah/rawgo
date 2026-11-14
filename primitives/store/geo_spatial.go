package store

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
)

const (
	storeWGS84SemiMajorAxis = 6378137.0
	storeWGS84Flattening    = 1.0 / 298.257223563
	storeWGS84SemiMinorAxis = storeWGS84SemiMajorAxis * (1.0 - storeWGS84Flattening)
	storeMeanEarthRadiusM   = 6371008.8
	storeGeohashAlphabet    = "0123456789bcdefghjkmnpqrstuvwxyz"
)

// GeoPoint represents a WGS-84 latitude/longitude coordinate pair for Eloquent `db:"geo"` fields.
type GeoPoint struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// NewGeoPoint constructs a GeoPoint from latitude and longitude in degrees.
func NewGeoPoint(lat, lon float64) GeoPoint {
	return GeoPoint{Lat: lat, Lon: lon}
}

// Valid reports whether the coordinate lies within valid WGS-84 bounds.
func (p GeoPoint) Valid() bool {
	return !math.IsNaN(p.Lat) && !math.IsNaN(p.Lon) &&
		!math.IsInf(p.Lat, 0) && !math.IsInf(p.Lon, 0) &&
		p.Lat >= -90.0 && p.Lat <= 90.0 &&
		p.Lon >= -180.0 && p.Lon <= 180.0
}

// IsZero reports whether both Lat and Lon are zero.
func (p GeoPoint) IsZero() bool {
	return p.Lat == 0 && p.Lon == 0
}

// String formats the coordinate as "lat,lon" with 6 decimal places.
func (p GeoPoint) String() string {
	return fmt.Sprintf("%.6f,%.6f", p.Lat, p.Lon)
}

// Geohash returns the Base-32 geohash string for the coordinate at the given precision (default 9).
func (p GeoPoint) Geohash(precision int) string {
	return EncodeStoreGeohash(p.Lat, p.Lon, precision)
}

// DistanceMeters returns the Haversine great-circle distance in meters to other.
func (p GeoPoint) DistanceMeters(other GeoPoint) float64 {
	return StoreHaversineMeters(p.Lat, p.Lon, other.Lat, other.Lon)
}

// VincentyMeters returns the WGS-84 ellipsoidal geodesic distance in meters to other.
func (p GeoPoint) VincentyMeters(other GeoPoint) float64 {
	return StoreVincentyMeters(p.Lat, p.Lon, other.Lat, other.Lon)
}

// ParseGeoPoint parses a GeoPoint from a GeoPoint struct, "lat,lon" string, WKT "POINT(lon lat)",
// JSON object {"lat":..,"lon":..}, [2]float64/[2]any slice, map[string]any, or struct with Lat/Lon fields.
func ParseGeoPoint(raw any) (GeoPoint, bool) {
	if raw == nil {
		return GeoPoint{}, false
	}
	switch v := raw.(type) {
	case GeoPoint:
		return v, v.Valid()
	case *GeoPoint:
		if v == nil {
			return GeoPoint{}, false
		}
		return *v, v.Valid()
	case [2]float64:
		pt := GeoPoint{Lat: v[0], Lon: v[1]}
		return pt, pt.Valid()
	case []float64:
		if len(v) >= 2 {
			pt := GeoPoint{Lat: v[0], Lon: v[1]}
			return pt, pt.Valid()
		}
		return GeoPoint{}, false
	case map[string]float64:
		lat, okLat := v["lat"]
		if !okLat {
			lat, okLat = v["latitude"]
		}
		lon, okLon := v["lon"]
		if !okLon {
			lon, okLon = v["lng"]
		}
		if !okLon {
			lon, okLon = v["longitude"]
		}
		if okLat && okLon {
			pt := GeoPoint{Lat: lat, Lon: lon}
			return pt, pt.Valid()
		}
		return GeoPoint{}, false
	case map[string]any:
		lat, okLat := parseAnyFloat(v["lat"])
		if !okLat {
			lat, okLat = parseAnyFloat(v["latitude"])
		}
		lon, okLon := parseAnyFloat(v["lon"])
		if !okLon {
			lon, okLon = parseAnyFloat(v["lng"])
		}
		if !okLon {
			lon, okLon = parseAnyFloat(v["longitude"])
		}
		if okLat && okLon {
			pt := GeoPoint{Lat: lat, Lon: lon}
			return pt, pt.Valid()
		}
		return GeoPoint{}, false
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return GeoPoint{}, false
		}
		// WKT POINT(lon lat)
		upper := strings.ToUpper(s)
		if strings.HasPrefix(upper, "POINT(") && strings.HasSuffix(upper, ")") {
			inner := strings.TrimSpace(s[len("POINT(") : len(s)-1])
			fields := strings.Fields(inner)
			if len(fields) == 2 {
				lon, err1 := strconv.ParseFloat(fields[0], 64)
				lat, err2 := strconv.ParseFloat(fields[1], 64)
				if err1 == nil && err2 == nil {
					pt := GeoPoint{Lat: lat, Lon: lon}
					return pt, pt.Valid()
				}
			}
		}
		// JSON object {"lat":..., "lon":...}
		if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
			var m map[string]any
			if err := json.Unmarshal([]byte(s), &m); err == nil {
				return ParseGeoPoint(m)
			}
		}
		// "lat,lon"
		parts := strings.Split(s, ",")
		if len(parts) == 2 {
			lat, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
			lon, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
			if err1 == nil && err2 == nil {
				pt := GeoPoint{Lat: lat, Lon: lon}
				return pt, pt.Valid()
			}
		}
		return GeoPoint{}, false
	}

	rv := reflect.ValueOf(raw)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return GeoPoint{}, false
		}
		rv = rv.Elem()
	}
	if rv.Kind() == reflect.Struct {
		latVal := rv.FieldByName("Lat")
		if !latVal.IsValid() {
			latVal = rv.FieldByName("Latitude")
		}
		lonVal := rv.FieldByName("Lon")
		if !lonVal.IsValid() {
			lonVal = rv.FieldByName("Lng")
		}
		if !lonVal.IsValid() {
			lonVal = rv.FieldByName("Longitude")
		}
		if latVal.IsValid() && lonVal.IsValid() {
			lat, ok1 := parseAnyFloat(latVal.Interface())
			lon, ok2 := parseAnyFloat(lonVal.Interface())
			if ok1 && ok2 {
				pt := GeoPoint{Lat: lat, Lon: lon}
				return pt, pt.Valid()
			}
		}
	}
	return GeoPoint{}, false
}

func parseAnyFloat(v any) (float64, bool) {
	if v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case float32:
		f := float64(n)
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	default:
		f, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(v)), 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	}
}

// StoreHaversineMeters computes the great-circle distance in meters between two WGS-84 coordinates.
func StoreHaversineMeters(lat1, lon1, lat2, lon2 float64) float64 {
	const degToRad = math.Pi / 180.0
	phi1 := lat1 * degToRad
	phi2 := lat2 * degToRad
	dPhi := (lat2 - lat1) * degToRad
	dLam := (lon2 - lon1) * degToRad

	sinDPhi := math.Sin(dPhi / 2.0)
	sinDLam := math.Sin(dLam / 2.0)
	a := sinDPhi*sinDPhi + math.Cos(phi1)*math.Cos(phi2)*sinDLam*sinDLam
	if a > 1.0 {
		a = 1.0
	} else if a < 0.0 {
		a = 0.0
	}
	c := 2.0 * math.Atan2(math.Sqrt(a), math.Sqrt(1.0-a))
	return storeMeanEarthRadiusM * c
}

// StoreVincentyMeters computes the geodesic distance in meters on the WGS-84 ellipsoid using Vincenty's inverse formula.
// Falls back to StoreHaversineMeters if nearly antipodal points fail to converge.
func StoreVincentyMeters(lat1, lon1, lat2, lon2 float64) float64 {
	if lat1 == lat2 && lon1 == lon2 {
		return 0
	}
	const degToRad = math.Pi / 180.0
	phi1 := lat1 * degToRad
	phi2 := lat2 * degToRad
	L := (lon2 - lon1) * degToRad

	U1 := math.Atan((1.0 - storeWGS84Flattening) * math.Tan(phi1))
	U2 := math.Atan((1.0 - storeWGS84Flattening) * math.Tan(phi2))
	sinU1, cosU1 := math.Sin(U1), math.Cos(U1)
	sinU2, cosU2 := math.Sin(U2), math.Cos(U2)

	lambda := L
	var sinSigma, cosSigma, sigma, sinAlpha, cosSqAlpha, cos2SigmaM float64
	converged := false

	for i := 0; i < 200; i++ {
		sinLambda := math.Sin(lambda)
		cosLambda := math.Cos(lambda)
		t1 := cosU2 * sinLambda
		t2 := cosU1*sinU2 - sinU1*cosU2*cosLambda
		sinSigma = math.Sqrt(t1*t1 + t2*t2)
		if sinSigma == 0 {
			return 0
		}
		cosSigma = sinU1*sinU2 + cosU1*cosU2*cosLambda
		sigma = math.Atan2(sinSigma, cosSigma)
		sinAlpha = cosU1 * cosU2 * sinLambda / sinSigma
		cosSqAlpha = 1.0 - sinAlpha*sinAlpha
		if cosSqAlpha != 0 {
			cos2SigmaM = cosSigma - 2.0*sinU1*sinU2/cosSqAlpha
		} else {
			cos2SigmaM = 0
		}
		C := (storeWGS84Flattening / 16.0) * cosSqAlpha * (4.0 + storeWGS84Flattening*(4.0-3.0*cosSqAlpha))
		lambdaPrev := lambda
		lambda = L + (1.0-C)*storeWGS84Flattening*sinAlpha*
			(sigma+C*sinSigma*(cos2SigmaM+C*cosSigma*(-1.0+2.0*cos2SigmaM*cos2SigmaM)))
		if math.Abs(lambda-lambdaPrev) <= 1e-12 {
			converged = true
			break
		}
	}
	if !converged {
		return StoreHaversineMeters(lat1, lon1, lat2, lon2)
	}

	uSq := cosSqAlpha * (storeWGS84SemiMajorAxis*storeWGS84SemiMajorAxis - storeWGS84SemiMinorAxis*storeWGS84SemiMinorAxis) /
		(storeWGS84SemiMinorAxis * storeWGS84SemiMinorAxis)
	A := 1.0 + (uSq/16384.0)*(4096.0+uSq*(-768.0+uSq*(320.0-175.0*uSq)))
	B := (uSq / 1024.0) * (256.0 + uSq*(-128.0+uSq*(74.0-47.0*uSq)))
	deltaSigma := B * sinSigma * (cos2SigmaM + (B/4.0)*(cosSigma*(-1.0+2.0*cos2SigmaM*cos2SigmaM)-
		(B/6.0)*cos2SigmaM*(-3.0+4.0*sinSigma*sinSigma)*(-3.0+4.0*cos2SigmaM*cos2SigmaM)))

	return storeWGS84SemiMinorAxis * A * (sigma - deltaSigma)
}

// EncodeStoreGeohash encodes (lat, lon) into a Base-32 geohash string of length precision (clamped to [1, 12]).
func EncodeStoreGeohash(lat, lon float64, precision int) string {
	if precision <= 0 {
		precision = 9
	}
	if precision > 12 {
		precision = 12
	}
	if lat < -90.0 {
		lat = -90.0
	} else if lat > 90.0 {
		lat = 90.0
	}
	if lon < -180.0 {
		lon = -180.0
	} else if lon > 180.0 {
		lon = 180.0
	}

	minLat, maxLat := -90.0, 90.0
	minLon, maxLon := -180.0, 180.0
	isEven := true
	bit := 0
	ch := 0
	out := make([]byte, 0, precision)

	for len(out) < precision {
		if isEven {
			mid := (minLon + maxLon) / 2.0
			if lon >= mid {
				ch = (ch << 1) | 1
				minLon = mid
			} else {
				ch = ch << 1
				maxLon = mid
			}
		} else {
			mid := (minLat + maxLat) / 2.0
			if lat >= mid {
				ch = (ch << 1) | 1
				minLat = mid
			} else {
				ch = ch << 1
				maxLat = mid
			}
		}
		isEven = !isEven
		bit++
		if bit == 5 {
			out = append(out, storeGeohashAlphabet[ch])
			bit = 0
			ch = 0
		}
	}
	return string(out)
}

// StoreBoundingBoxForRadius returns the bounding box (minLat, minLon, maxLat, maxLon) enclosing a circle of radiusMeters around (lat, lon).
func StoreBoundingBoxForRadius(lat, lon, radiusMeters float64) (minLat, minLon, maxLat, maxLon float64) {
	if radiusMeters <= 0 {
		return lat, lon, lat, lon
	}
	const radToDeg = 180.0 / math.Pi
	const degToRad = math.Pi / 180.0
	angDist := radiusMeters / storeMeanEarthRadiusM
	dLat := angDist * radToDeg
	minLat = math.Max(-90.0, lat-dLat)
	maxLat = math.Min(90.0, lat+dLat)

	cosLat := math.Cos(lat * degToRad)
	if minLat > -90.0 && maxLat < 90.0 && math.Abs(cosLat) > 1e-9 {
		sinAng := math.Sin(angDist)
		ratio := sinAng / cosLat
		if ratio < 1.0 {
			dLon := math.Asin(ratio) * radToDeg
			minLon = lon - dLon
			maxLon = lon + dLon
			if minLon < -180.0 {
				minLon += 360.0
			}
			if maxLon > 180.0 {
				maxLon -= 360.0
			}
			return minLat, minLon, maxLat, maxLon
		}
	}
	return minLat, -180.0, maxLat, 180.0
}

// StorePointInBBox reports whether (lat, lon) lies inside the bounding box [minLat, maxLat] x [minLon, maxLon],
// supporting antimeridian wrap when minLon > maxLon.
func StorePointInBBox(lat, lon, minLat, minLon, maxLat, maxLon float64) bool {
	if lat < minLat || lat > maxLat {
		return false
	}
	if minLon <= maxLon {
		return lon >= minLon && lon <= maxLon
	}
	return lon >= minLon || lon <= maxLon
}

// StorePointInPolygon reports whether (lat, lon) lies inside or on the boundary of polygon
// (where each vertex is [2]float64{lat, lon}) using ray-casting.
func StorePointInPolygon(lat, lon float64, polygon [][2]float64) bool {
	n := len(polygon)
	if n < 3 {
		return false
	}
	inside := false
	j := n - 1
	for i := 0; i < n; i++ {
		yi, xi := polygon[i][0], polygon[i][1]
		yj, xj := polygon[j][0], polygon[j][1]

		if math.Abs(lat-yi) <= 1e-11 && math.Abs(lon-xi) <= 1e-11 {
			return true
		}
		if storePointOnSegment(lon, lat, xi, yi, xj, yj) {
			return true
		}
		intersect := ((yi > lat) != (yj > lat)) &&
			(lon < (xj-xi)*(lat-yi)/(yj-yi)+xi)
		if intersect {
			inside = !inside
		}
		j = i
	}
	return inside
}

func storePointOnSegment(px, py, x1, y1, x2, y2 float64) bool {
	cross := (px-x1)*(y2-y1) - (py-y1)*(x2-x1)
	if math.Abs(cross) > 1e-10 {
		return false
	}
	minX, maxX := math.Min(x1, x2)-1e-11, math.Max(x1, x2)+1e-11
	minY, maxY := math.Min(y1, y2)-1e-11, math.Max(y1, y2)+1e-11
	return px >= minX && px <= maxX && py >= minY && py <= maxY
}

func (mq *ModelQuery[T]) extractRecordGeoPoint(r Record, column string) (GeoPoint, bool) {
	if r == nil {
		return GeoPoint{}, false
	}
	col := strings.TrimSpace(column)
	if col == "" && mq != nil && mq.meta != nil && mq.meta.GeoField != nil {
		col = mq.meta.GeoField.Column
	}
	if col != "" {
		if raw, ok := r[col]; ok && raw != nil {
			if pt, ok := ParseGeoPoint(raw); ok {
				return pt, true
			}
		}
		// Check case-insensitive / struct field name mapping
		if mq != nil && mq.meta != nil {
			for _, fm := range mq.meta.Fields {
				if strings.EqualFold(fm.Column, col) || strings.EqualFold(fm.StructFieldName, col) {
					if raw, ok := r[fm.Column]; ok && raw != nil {
						if pt, ok := ParseGeoPoint(raw); ok {
							return pt, true
						}
					}
				}
			}
		}
		// Check "lat_col,lon_col" pair syntax
		if strings.Contains(col, ",") {
			parts := strings.Split(col, ",")
			if len(parts) == 2 {
				lat, ok1 := parseAnyFloat(r[strings.TrimSpace(parts[0])])
				lon, ok2 := parseAnyFloat(r[strings.TrimSpace(parts[1])])
				if ok1 && ok2 {
					pt := GeoPoint{Lat: lat, Lon: lon}
					return pt, pt.Valid()
				}
			}
		}
		// Check <col>_lat and <col>_lon
		if lat, ok1 := parseAnyFloat(r[col+"_lat"]); ok1 {
			if lon, ok2 := parseAnyFloat(r[col+"_lon"]); ok2 {
				pt := GeoPoint{Lat: lat, Lon: lon}
				return pt, pt.Valid()
			}
		}
	}
	// Fallback to canonical lat/lon or latitude/longitude columns
	if lat, ok1 := parseAnyFloat(r["lat"]); ok1 {
		if lon, ok2 := parseAnyFloat(r["lon"]); ok2 {
			pt := GeoPoint{Lat: lat, Lon: lon}
			return pt, pt.Valid()
		}
		if lon, ok2 := parseAnyFloat(r["lng"]); ok2 {
			pt := GeoPoint{Lat: lat, Lon: lon}
			return pt, pt.Valid()
		}
	}
	if lat, ok1 := parseAnyFloat(r["latitude"]); ok1 {
		if lon, ok2 := parseAnyFloat(r["longitude"]); ok2 {
			pt := GeoPoint{Lat: lat, Lon: lon}
			return pt, pt.Valid()
		}
	}
	return GeoPoint{}, false
}

// WhereWithinRadius filters records whose `db:"geo"` column lies within radiusMeters (Haversine great-circle distance)
// of (lat, lon), applying a fast bounding-box pre-filter before exact geodesic evaluation.
func (mq *ModelQuery[T]) WhereWithinRadius(column string, lat, lon, radiusMeters float64) *ModelQuery[T] {
	mq = mq.cow()
	minLat, minLon, maxLat, maxLon := StoreBoundingBoxForRadius(lat, lon, radiusMeters)
	mq.predicates = append(mq.predicates, func(r Record) bool {
		if radiusMeters < 0 {
			return false
		}
		pt, ok := mq.extractRecordGeoPoint(r, column)
		if !ok {
			return false
		}
		if !StorePointInBBox(pt.Lat, pt.Lon, minLat, minLon, maxLat, maxLon) {
			return false
		}
		return StoreHaversineMeters(lat, lon, pt.Lat, pt.Lon) <= radiusMeters
	})
	return mq
}

// WhereWithinVincentyRadius filters records whose db:"geo" column lies within radiusMeters (WGS-84 Vincenty ellipsoidal distance)
// of (lat, lon), applying a bounding-box pre-filter before exact ellipsoidal evaluation.
func (mq *ModelQuery[T]) WhereWithinVincentyRadius(column string, lat, lon, radiusMeters float64) *ModelQuery[T] {
	mq = mq.cow()
	// Pad bounding box by 0.5% to account for ellipsoidal oblateness vs mean spherical radius.
	minLat, minLon, maxLat, maxLon := StoreBoundingBoxForRadius(lat, lon, radiusMeters*1.005)
	mq.predicates = append(mq.predicates, func(r Record) bool {
		if radiusMeters < 0 {
			return false
		}
		pt, ok := mq.extractRecordGeoPoint(r, column)
		if !ok {
			return false
		}
		if !StorePointInBBox(pt.Lat, pt.Lon, minLat, minLon, maxLat, maxLon) {
			return false
		}
		return StoreVincentyMeters(lat, lon, pt.Lat, pt.Lon) <= radiusMeters
	})
	return mq
}

// WhereWithinBBox filters records whose db:"geo" column lies within the bounding box [minLat, maxLat] x [minLon, maxLon].
func (mq *ModelQuery[T]) WhereWithinBBox(column string, minLat, minLon, maxLat, maxLon float64) *ModelQuery[T] {
	mq = mq.cow()
	mq.predicates = append(mq.predicates, func(r Record) bool {
		pt, ok := mq.extractRecordGeoPoint(r, column)
		if !ok {
			return false
		}
		return StorePointInBBox(pt.Lat, pt.Lon, minLat, minLon, maxLat, maxLon)
	})
	return mq
}

// WhereInPolygon filters records whose db:"geo" column lies inside or on the boundary of polygon
// (where each vertex is [2]float64{lat, lon}), using a bounding-box pre-filter and ray-casting containment.
func (mq *ModelQuery[T]) WhereInPolygon(column string, polygon [][2]float64) *ModelQuery[T] {
	mq = mq.cow()
	ring := make([][2]float64, len(polygon))
	copy(ring, polygon)
	minLat, minLon := 90.0, 180.0
	maxLat, maxLon := -90.0, -180.0
	for _, v := range ring {
		if v[0] < minLat {
			minLat = v[0]
		}
		if v[0] > maxLat {
			maxLat = v[0]
		}
		if v[1] < minLon {
			minLon = v[1]
		}
		if v[1] > maxLon {
			maxLon = v[1]
		}
	}
	mq.predicates = append(mq.predicates, func(r Record) bool {
		if len(ring) < 3 {
			return false
		}
		pt, ok := mq.extractRecordGeoPoint(r, column)
		if !ok {
			return false
		}
		if pt.Lat < minLat || pt.Lat > maxLat || pt.Lon < minLon || pt.Lon > maxLon {
			return false
		}
		return StorePointInPolygon(pt.Lat, pt.Lon, ring)
	})
	return mq
}

// WhereGeohashPrefix filters records whose geohash (stored or computed from column) starts with prefix.
func (mq *ModelQuery[T]) WhereGeohashPrefix(column, prefix string) *ModelQuery[T] {
	mq = mq.cow()
	cleanPrefix := strings.ToLower(strings.TrimSpace(prefix))
	mq.predicates = append(mq.predicates, func(r Record) bool {
		if cleanPrefix == "" {
			return true
		}
		if mq != nil && mq.meta != nil {
			if ghCol, ok := mq.meta.GeohashForColumn[strings.TrimSpace(column)]; ok && ghCol != "" {
				if gh := strings.ToLower(strings.TrimSpace(r.String(ghCol))); gh != "" {
					return strings.HasPrefix(gh, cleanPrefix)
				}
			}
		}
		pt, ok := mq.extractRecordGeoPoint(r, column)
		if !ok {
			return false
		}
		gh := EncodeStoreGeohash(pt.Lat, pt.Lon, len(cleanPrefix))
		return strings.HasPrefix(gh, cleanPrefix)
	})
	return mq
}

// OrderByDistance sorts matching models by geodesic distance from (lat, lon) ascending (or descending if desc[0] == true).
func (mq *ModelQuery[T]) OrderByDistance(column string, lat, lon float64, desc ...bool) *ModelQuery[T] {
	mq = mq.cow()
	isDesc := len(desc) > 0 && desc[0]
	mq.customRecordSorter = func(a, b Record) bool {
		ptA, okA := mq.extractRecordGeoPoint(a, column)
		ptB, okB := mq.extractRecordGeoPoint(b, column)
		if okA != okB {
			return okA
		}
		if !okA && !okB {
			return a.String("id") < b.String("id")
		}
		distA := StoreHaversineMeters(lat, lon, ptA.Lat, ptA.Lon)
		distB := StoreHaversineMeters(lat, lon, ptB.Lat, ptB.Lon)
		if math.Abs(distA-distB) <= 1e-6 {
			return a.String("id") < b.String("id")
		}
		if isDesc {
			return distA > distB
		}
		return distA < distB
	}
	return mq
}
