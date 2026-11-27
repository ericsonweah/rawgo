package geo

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	// WGS-84 ellipsoid parameters.
	EarthRadiusMeters        = 6371008.8
	WGS84SemiMajorAxisMeters = 6378137.0
	WGS84Flattening          = 1.0 / 298.257223563
	WGS84SemiMinorAxisMeters = WGS84SemiMajorAxisMeters * (1.0 - WGS84Flattening)

	degToRad = math.Pi / 180.0
	radToDeg = 180.0 / math.Pi

	geohashAlphabet = "0123456789bcdefghjkmnpqrstuvwxyz"
)

// Sentinel errors returned by primitives/geo.
var (
	ErrInvalidPoint    = errors.New("geo: invalid latitude/longitude coordinates")
	ErrInvalidGeohash  = errors.New("geo: invalid geohash string")
	ErrInvalidCellID   = errors.New("geo: invalid S2-style cell ID")
	ErrInvalidPolygon  = errors.New("geo: polygon requires at least 3 vertices")
	ErrInvalidGeofence = errors.New("geo: invalid geofence definition")
)

// Point represents a geographic coordinate in WGS-84 degrees (Latitude in [-90, 90], Longitude in [-180, 180]).
type Point struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// Valid reports whether Lat is within [-90, 90] and Lon is within [-180, 180] and neither is NaN/Inf.
func (p Point) Valid() bool {
	if math.IsNaN(p.Lat) || math.IsNaN(p.Lon) || math.IsInf(p.Lat, 0) || math.IsInf(p.Lon, 0) {
		return false
	}
	return p.Lat >= -90.0 && p.Lat <= 90.0 && p.Lon >= -180.0 && p.Lon <= 180.0
}

// String formats p as "lat,lon".
func (p Point) String() string {
	return fmt.Sprintf("%.6f,%.6f", p.Lat, p.Lon)
}

// ParsePoint parses a "lat,lon" string into a Point.
func ParsePoint(raw string) (Point, error) {
	s := strings.TrimSpace(raw)
	parts := strings.Split(s, ",")
	if len(parts) != 2 {
		return Point{}, fmt.Errorf("%w: %q", ErrInvalidPoint, raw)
	}
	lat, err1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	lon, err2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if err1 != nil || err2 != nil {
		return Point{}, fmt.Errorf("%w: %q", ErrInvalidPoint, raw)
	}
	pt := Point{Lat: lat, Lon: lon}
	if !pt.Valid() {
		return Point{}, fmt.Errorf("%w: (%f, %f)", ErrInvalidPoint, lat, lon)
	}
	return pt, nil
}

// HaversineMeters computes the great-circle distance in meters between a and b using the Haversine formula.
func HaversineMeters(a, b Point) float64 {
	dLat := (b.Lat - a.Lat) * degToRad
	dLon := (b.Lon - a.Lon) * degToRad
	lat1 := a.Lat * degToRad
	lat2 := b.Lat * degToRad

	sinDLat := math.Sin(dLat / 2.0)
	sinDLon := math.Sin(dLon / 2.0)
	h := sinDLat*sinDLat + math.Cos(lat1)*math.Cos(lat2)*sinDLon*sinDLon
	if h > 1.0 {
		h = 1.0
	}
	return 2.0 * EarthRadiusMeters * math.Asin(math.Sqrt(h))
}

// HaversineKm computes the great-circle distance in kilometers between a and b.
func HaversineKm(a, b Point) float64 {
	return HaversineMeters(a, b) / 1000.0
}

// VincentyMeters computes the geodesic distance in meters on the WGS-84 ellipsoid using Vincenty's inverse formula.
// For nearly antipodal points where iteration does not converge within 200 steps, it falls back to HaversineMeters.
func VincentyMeters(a, b Point) float64 {
	dist, _, _ := VincentyInverse(a, b)
	return dist
}

// VincentyInverse computes the WGS-84 ellipsoidal distance in meters plus initial and final forward azimuths in degrees [0, 360).
func VincentyInverse(a, b Point) (distanceMeters, initialBearingDeg, finalBearingDeg float64) {
	if a.Lat == b.Lat && a.Lon == b.Lon {
		return 0, 0, 0
	}
	phi1 := a.Lat * degToRad
	phi2 := b.Lat * degToRad
	L := (b.Lon - a.Lon) * degToRad

	U1 := math.Atan((1.0 - WGS84Flattening) * math.Tan(phi1))
	U2 := math.Atan((1.0 - WGS84Flattening) * math.Tan(phi2))
	sinU1, cosU1 := math.Sin(U1), math.Cos(U1)
	sinU2, cosU2 := math.Sin(U2), math.Cos(U2)

	lambda := L
	var (
		sinSigma   float64
		cosSigma   float64
		sigma      float64
		sinAlpha   float64
		cosSqAlpha float64
		cos2SigmaM float64
		sinLambda  float64
		cosLambda  float64
	)

	converged := false
	for iter := 0; iter < 200; iter++ {
		sinLambda = math.Sin(lambda)
		cosLambda = math.Cos(lambda)
		t1 := cosU2 * sinLambda
		t2 := cosU1*sinU2 - sinU1*cosU2*cosLambda
		sinSigma = math.Sqrt(t1*t1 + t2*t2)
		if sinSigma == 0 {
			return 0, 0, 0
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
		C := (WGS84Flattening / 16.0) * cosSqAlpha * (4.0 + WGS84Flattening*(4.0-3.0*cosSqAlpha))
		lambdaPrev := lambda
		lambda = L + (1.0-C)*WGS84Flattening*sinAlpha*(sigma+C*sinSigma*(cos2SigmaM+C*cosSigma*(-1.0+2.0*cos2SigmaM*cos2SigmaM)))
		if math.Abs(lambda-lambdaPrev) <= 1e-12 {
			converged = true
			break
		}
	}
	if !converged {
		return HaversineMeters(a, b), InitialBearing(a, b), InitialBearing(b, a)
	}

	uSq := cosSqAlpha * (WGS84SemiMajorAxisMeters*WGS84SemiMajorAxisMeters - WGS84SemiMinorAxisMeters*WGS84SemiMinorAxisMeters) / (WGS84SemiMinorAxisMeters * WGS84SemiMinorAxisMeters)
	A := 1.0 + (uSq/16384.0)*(4096.0+uSq*(-768.0+uSq*(320.0-175.0*uSq)))
	B := (uSq / 1024.0) * (256.0 + uSq*(-128.0+uSq*(74.0-47.0*uSq)))
	deltaSigma := B * sinSigma * (cos2SigmaM + (B/4.0)*(cosSigma*(-1.0+2.0*cos2SigmaM*cos2SigmaM)-(B/6.0)*cos2SigmaM*(-3.0+4.0*sinSigma*sinSigma)*(-3.0+4.0*cos2SigmaM*cos2SigmaM)))

	dist := WGS84SemiMinorAxisMeters * A * (sigma - deltaSigma)
	alpha1 := math.Atan2(cosU2*sinLambda, cosU1*sinU2-sinU1*cosU2*cosLambda) * radToDeg
	alpha2 := math.Atan2(cosU1*sinLambda, -sinU1*cosU2+cosU1*sinU2*cosLambda) * radToDeg
	initialBearingDeg = math.Mod(alpha1+360.0, 360.0)
	finalBearingDeg = math.Mod(alpha2+360.0, 360.0)
	return dist, initialBearingDeg, finalBearingDeg
}

// InitialBearing returns the initial forward bearing in degrees [0, 360) from a to b.
func InitialBearing(a, b Point) float64 {
	lat1 := a.Lat * degToRad
	lat2 := b.Lat * degToRad
	dLon := (b.Lon - a.Lon) * degToRad
	y := math.Sin(dLon) * math.Cos(lat2)
	x := math.Cos(lat1)*math.Sin(lat2) - math.Sin(lat1)*math.Cos(lat2)*math.Cos(dLon)
	brng := math.Atan2(y, x) * radToDeg
	return math.Mod(brng+360.0, 360.0)
}

// DestinationPoint returns the Point reached by traveling distanceMeters from origin along bearingDeg.
func DestinationPoint(origin Point, distanceMeters, bearingDeg float64) Point {
	delta := distanceMeters / EarthRadiusMeters
	theta := bearingDeg * degToRad
	phi1 := origin.Lat * degToRad
	lambda1 := origin.Lon * degToRad

	sinPhi2 := math.Sin(phi1)*math.Cos(delta) + math.Cos(phi1)*math.Sin(delta)*math.Cos(theta)
	phi2 := math.Asin(clampFloat(sinPhi2, -1.0, 1.0))
	y := math.Sin(theta) * math.Sin(delta) * math.Cos(phi1)
	x := math.Cos(delta) - math.Sin(phi1)*sinPhi2
	lambda2 := lambda1 + math.Atan2(y, x)

	lon := math.Mod((lambda2*radToDeg)+540.0, 360.0) - 180.0
	return Point{Lat: phi2 * radToDeg, Lon: lon}
}

// BBox represents an axis-aligned geographic bounding box.
type BBox struct {
	MinLat float64 `json:"min_lat"`
	MinLon float64 `json:"min_lon"`
	MaxLat float64 `json:"max_lat"`
	MaxLon float64 `json:"max_lon"`
}

// BBoxFromPoint creates a degenerate BBox containing a single Point.
func BBoxFromPoint(p Point) BBox {
	return BBox{MinLat: p.Lat, MinLon: p.Lon, MaxLat: p.Lat, MaxLon: p.Lon}
}

// BBoxFromCenterRadius returns a bounding box enclosing all points within radiusMeters of center.
func BBoxFromCenterRadius(center Point, radiusMeters float64) BBox {
	if radiusMeters <= 0 {
		return BBoxFromPoint(center)
	}
	latDelta := (radiusMeters / EarthRadiusMeters) * radToDeg
	cosLat := math.Cos(center.Lat * degToRad)
	lonDelta := 180.0
	if cosLat > 1e-6 {
		lonDelta = (radiusMeters / (EarthRadiusMeters * cosLat)) * radToDeg
	}
	return BBox{
		MinLat: clampFloat(center.Lat-latDelta, -90.0, 90.0),
		MinLon: clampFloat(center.Lon-lonDelta, -180.0, 180.0),
		MaxLat: clampFloat(center.Lat+latDelta, -90.0, 90.0),
		MaxLon: clampFloat(center.Lon+lonDelta, -180.0, 180.0),
	}
}

// Contains reports whether p lies inside or on the boundary of b.
func (b BBox) Contains(p Point) bool {
	return p.Lat >= b.MinLat && p.Lat <= b.MaxLat && p.Lon >= b.MinLon && p.Lon <= b.MaxLon
}

// Intersects reports whether b and other overlap.
func (b BBox) Intersects(other BBox) bool {
	return b.MinLat <= other.MaxLat && b.MaxLat >= other.MinLat &&
		b.MinLon <= other.MaxLon && b.MaxLon >= other.MinLon
}

// Union returns the smallest BBox enclosing both b and other.
func (b BBox) Union(other BBox) BBox {
	return BBox{
		MinLat: math.Min(b.MinLat, other.MinLat),
		MinLon: math.Min(b.MinLon, other.MinLon),
		MaxLat: math.Max(b.MaxLat, other.MaxLat),
		MaxLon: math.Max(b.MaxLon, other.MaxLon),
	}
}

// AreaDegrees2 returns the planar area in square degrees used for R-Tree enlargement heuristics.
func (b BBox) AreaDegrees2() float64 {
	dLat := math.Max(0, b.MaxLat-b.MinLat)
	dLon := math.Max(0, b.MaxLon-b.MinLon)
	return dLat * dLon
}

// Center returns the midpoint of b.
func (b BBox) Center() Point {
	return Point{
		Lat: (b.MinLat + b.MaxLat) / 2.0,
		Lon: (b.MinLon + b.MaxLon) / 2.0,
	}
}

// Polygon represents a 2D geographic polygon with an exterior ring and optional interior exclusion holes.
type Polygon struct {
	Exterior []Point   `json:"exterior"`
	Holes    [][]Point `json:"holes,omitempty"`
}

// Valid reports whether the polygon has at least 3 vertices in its exterior ring.
func (poly Polygon) Valid() bool {
	return len(poly.Exterior) >= 3
}

// Bounds returns the minimum bounding box of the polygon's exterior ring.
func (poly Polygon) Bounds() BBox {
	if len(poly.Exterior) == 0 {
		return BBox{}
	}
	b := BBoxFromPoint(poly.Exterior[0])
	for _, pt := range poly.Exterior[1:] {
		b = b.Union(BBoxFromPoint(pt))
	}
	return b
}

// Contains reports whether p is inside the polygon's exterior ring and not inside any interior hole.
func (poly Polygon) Contains(p Point) bool {
	if len(poly.Exterior) < 3 {
		return false
	}
	if !poly.Bounds().Contains(p) {
		return false
	}
	if !ringContainsPoint(poly.Exterior, p) {
		return false
	}
	for _, hole := range poly.Holes {
		if len(hole) >= 3 && ringContainsPoint(hole, p) {
			return false
		}
	}
	return true
}

func ringContainsPoint(ring []Point, p Point) bool {
	inside := false
	n := len(ring)
	j := n - 1
	for i := 0; i < n; i++ {
		yi, xi := ring[i].Lat, ring[i].Lon
		yj, xj := ring[j].Lat, ring[j].Lon

		// Check if point lies on vertex
		if math.Abs(xi-p.Lon) < 1e-12 && math.Abs(yi-p.Lat) < 1e-12 {
			return true
		}
		intersect := ((yi > p.Lat) != (yj > p.Lat)) &&
			(p.Lon < (xj-xi)*(p.Lat-yi)/(yj-yi)+xi)
		if intersect {
			inside = !inside
		}
		j = i
	}
	return inside
}

// EncodeGeohash encodes (lat, lon) into a Base-32 geohash string of length precision (default 9, clamped to [1, 12]).
func EncodeGeohash(lat, lon float64, precision int) string {
	if precision <= 0 {
		precision = 9
	}
	if precision > 12 {
		precision = 12
	}
	minLat, maxLat := -90.0, 90.0
	minLon, maxLon := -180.0, 180.0

	var out strings.Builder
	out.Grow(precision)

	isEven := true
	bit := 0
	chIdx := 0

	for out.Len() < precision {
		if isEven {
			mid := (minLon + maxLon) / 2.0
			if lon >= mid {
				chIdx = (chIdx << 1) | 1
				minLon = mid
			} else {
				chIdx = chIdx << 1
				maxLon = mid
			}
		} else {
			mid := (minLat + maxLat) / 2.0
			if lat >= mid {
				chIdx = (chIdx << 1) | 1
				minLat = mid
			} else {
				chIdx = chIdx << 1
				maxLat = mid
			}
		}
		isEven = !isEven
		bit++
		if bit == 5 {
			out.WriteByte(geohashAlphabet[chIdx])
			bit = 0
			chIdx = 0
		}
	}
	return out.String()
}

// DecodeGeohash decodes a Base-32 geohash string into its center Point and bounding BBox.
func DecodeGeohash(hash string) (Point, BBox, error) {
	h := strings.ToLower(strings.TrimSpace(hash))
	if h == "" {
		return Point{}, BBox{}, ErrInvalidGeohash
	}
	minLat, maxLat := -90.0, 90.0
	minLon, maxLon := -180.0, 180.0
	isEven := true

	for i := 0; i < len(h); i++ {
		idx := strings.IndexByte(geohashAlphabet, h[i])
		if idx < 0 {
			return Point{}, BBox{}, fmt.Errorf("%w: invalid character %q in %q", ErrInvalidGeohash, h[i], hash)
		}
		for mask := 16; mask > 0; mask >>= 1 {
			if isEven {
				mid := (minLon + maxLon) / 2.0
				if idx&mask != 0 {
					minLon = mid
				} else {
					maxLon = mid
				}
			} else {
				mid := (minLat + maxLat) / 2.0
				if idx&mask != 0 {
					minLat = mid
				} else {
					maxLat = mid
				}
			}
			isEven = !isEven
		}
	}
	box := BBox{MinLat: minLat, MinLon: minLon, MaxLat: maxLat, MaxLon: maxLon}
	return box.Center(), box, nil
}

// GeohashNeighbors returns the 8 adjacent Geohash cells (N, NE, E, SE, S, SW, W, NW) at the same precision.
func GeohashNeighbors(hash string) ([8]string, error) {
	var out [8]string
	center, box, err := DecodeGeohash(hash)
	if err != nil {
		return out, err
	}
	prec := len(strings.TrimSpace(hash))
	dLat := box.MaxLat - box.MinLat
	dLon := box.MaxLon - box.MinLon

	offsets := [8][2]float64{
		{dLat, 0},     // N
		{dLat, dLon},  // NE
		{0, dLon},     // E
		{-dLat, dLon}, // SE
		{-dLat, 0},    // S
		{-dLat, -dLon}, // SW
		{0, -dLon},    // W
		{dLat, -dLon}, // NW
	}
	for i, off := range offsets {
		lat := clampFloat(center.Lat+off[0], -89.999999, 89.999999)
		lon := math.Mod(center.Lon+off[1]+540.0, 360.0) - 180.0
		out[i] = EncodeGeohash(lat, lon, prec)
	}
	return out, nil
}

// CellID is an S2-style 64-bit hierarchical spatial cell identifier encoding a cube face (3 bits),
// a 2D Hilbert curve position (up to 30 levels = 60 bits), and a sentinel lowest-set bit encoding level.
type CellID uint64

const maxCellLevel = 28

// PointToCellID projects p onto one of 6 cube faces and encodes its 2D Hilbert curve index at level [0, 28].
func PointToCellID(p Point, level int) CellID {
	if level < 0 {
		level = 0
	}
	if level > maxCellLevel {
		level = maxCellLevel
	}
	face, u, v := latLonToFaceUV(p.Lat, p.Lon)
	gridSize := uint32(1) << uint(level)
	ix := uint32(clampFloat((u+1.0)*0.5*float64(gridSize), 0, float64(gridSize-1)))
	iy := uint32(clampFloat((v+1.0)*0.5*float64(gridSize), 0, float64(gridSize-1)))
	hilbert := xyToHilbert(level, ix, iy)

	// Layout: [3-bit face][56-bit hilbert shifted to MSB][1-bit sentinel]
	shift := uint(2*(maxCellLevel-level) + 1)
	sentinel := uint64(1) << uint(2*(maxCellLevel-level))
	return CellID((uint64(face) << 61) | (hilbert << shift) | sentinel)
}

// Face returns the cube face [0, 5] of the CellID.
func (c CellID) Face() int {
	return int((uint64(c) >> 61) & 0x7)
}

// Level returns the resolution level [0, 28] of the CellID.
func (c CellID) Level() int {
	v := uint64(c)
	if v == 0 {
		return 0
	}
	lsb := v & -v
	tz := 0
	for (lsb>>uint(tz))&1 == 0 && tz < 61 {
		tz++
	}
	lvl := maxCellLevel - (tz / 2)
	if lvl < 0 {
		return 0
	}
	if lvl > maxCellLevel {
		return maxCellLevel
	}
	return lvl
}

// Parent returns the ancestor CellID at targetLevel (where 0 <= targetLevel <= c.Level()).
func (c CellID) Parent(targetLevel int) CellID {
	if targetLevel < 0 {
		targetLevel = 0
	}
	cur := c.Level()
	if targetLevel >= cur {
		return c
	}
	newSentinel := uint64(1) << uint(2*(maxCellLevel-targetLevel))
	mask := ^(newSentinel - 1)
	return CellID((uint64(c) & mask) | newSentinel)
}

// RangeMin returns the minimum leaf CellID contained within c's subtree.
func (c CellID) RangeMin() CellID {
	lsb := uint64(c) & -uint64(c)
	return CellID(uint64(c) - (lsb - 1))
}

// RangeMax returns the maximum leaf CellID contained within c's subtree.
func (c CellID) RangeMax() CellID {
	lsb := uint64(c) & -uint64(c)
	return CellID(uint64(c) + (lsb - 1))
}

// Token returns a compact hexadecimal token representation of the CellID.
func (c CellID) Token() string {
	return fmt.Sprintf("%016x", uint64(c))
}

// CellIDToPoint decodes the center Point of c.
func CellIDToPoint(c CellID) Point {
	lvl := c.Level()
	if lvl == 0 {
		return faceUVToLatLon(c.Face(), 0, 0)
	}
	shift := uint(2*(maxCellLevel-lvl) + 1)
	hilbert := (uint64(c) & ((uint64(1) << 61) - 1)) >> shift
	ix, iy := hilbertToXY(lvl, hilbert)
	gridSize := float64(uint32(1) << uint(lvl))
	u := ((float64(ix)+0.5)/gridSize)*2.0 - 1.0
	v := ((float64(iy)+0.5)/gridSize)*2.0 - 1.0
	return faceUVToLatLon(c.Face(), u, v)
}

func latLonToFaceUV(lat, lon float64) (face int, u, v float64) {
	phi := lat * degToRad
	theta := lon * degToRad
	cosPhi := math.Cos(phi)
	x := cosPhi * math.Cos(theta)
	y := cosPhi * math.Sin(theta)
	z := math.Sin(phi)

	ax, ay, az := math.Abs(x), math.Abs(y), math.Abs(z)
	switch {
	case ax >= ay && ax >= az:
		if x >= 0 {
			return 0, y / ax, z / ax
		}
		return 3, -y / ax, z / ax
	case ay >= ax && ay >= az:
		if y >= 0 {
			return 1, -x / ay, z / ay
		}
		return 4, x / ay, z / ay
	default:
		if z >= 0 {
			return 2, -y / az, -x / az
		}
		return 5, -y / az, x / az
	}
}

func faceUVToLatLon(face int, u, v float64) Point {
	var x, y, z float64
	switch face {
	case 0:
		x, y, z = 1, u, v
	case 1:
		x, y, z = -u, 1, v
	case 2:
		x, y, z = -v, -u, 1
	case 3:
		x, y, z = -1, -u, v
	case 4:
		x, y, z = u, -1, v
	default:
		x, y, z = v, -u, -1
	}
	norm := math.Sqrt(x*x + y*y + z*z)
	lat := math.Asin(clampFloat(z/norm, -1.0, 1.0)) * radToDeg
	lon := math.Atan2(y, x) * radToDeg
	return Point{Lat: lat, Lon: lon}
}

func xyToHilbert(level int, x, y uint32) uint64 {
	var d uint64
	for s := uint32(1) << uint(level-1); s > 0; s >>= 1 {
		var rx, ry uint32
		if (x & s) > 0 {
			rx = 1
		}
		if (y & s) > 0 {
			ry = 1
		}
		d += uint64(s) * uint64(s) * uint64((3*rx)^ry)
		x, y = rotHilbert(s, x, y, rx, ry)
	}
	return d
}

func hilbertToXY(level int, d uint64) (x, y uint32) {
	t := d
	n := uint32(1) << uint(level)
	for s := uint32(1); s < n; s <<= 1 {
		rx := uint32(1 & (t / 2))
		ry := uint32(1 & (t ^ uint64(rx)))
		x, y = rotHilbert(s, x, y, rx, ry)
		x += s * rx
		y += s * ry
		t /= 4
	}
	return x, y
}

func rotHilbert(n, x, y, rx, ry uint32) (uint32, uint32) {
	if ry == 0 {
		if rx == 1 {
			x = n - 1 - x
			y = n - 1 - y
		}
		return y, x
	}
	return x, y
}

func clampFloat(v, minVal, maxVal float64) float64 {
	if v < minVal {
		return minVal
	}
	if v > maxVal {
		return maxVal
	}
	return v
}
