package geo

import (
	"math"
	"sort"
)

// Origin: RawGo Hilbert Curve Spatial Packer (synchronized with primitives/spatial).
// Maintains standalone independence of primitives/geo while providing 32-bit 2D
// Hilbert curve quantization and spatial locality sorting over geographic coordinates.

// HilbertLatLonCode maps a geographic (lat, lon) in [-90..90] x [-180..180]
// to a 32-bit 2D Hilbert space-filling curve index.
func HilbertLatLonCode(lat, lon float64) uint32 {
	normX := (math.Max(-180, math.Min(180, lon)) + 180.0) / 360.0
	normY := (math.Max(-90, math.Min(90, lat)) + 90.0) / 180.0
	qx := uint32(normX * 65535.0)
	qy := uint32(normY * 65535.0)

	var d uint32
	for s := uint32(1 << 15); s > 0; s >>= 1 {
		var rx, ry uint32
		if (qx & s) > 0 {
			rx = 1
		}
		if (qy & s) > 0 {
			ry = 1
		}
		d += s * s * ((3 * rx) ^ ry)
		if ry == 0 {
			if rx == 1 {
				qx = (1 << 16) - 1 - qx
				qy = (1 << 16) - 1 - qy
			}
			qx, qy = qy, qx
		}
	}
	return d
}

// HilbertIndexedLocation pairs a named geographic point with its 32-bit Hilbert curve index.
type HilbertIndexedLocation struct {
	ID          string  `json:"id"`
	Lat         float64 `json:"lat"`
	Lon         float64 `json:"lon"`
	HilbertCode uint32  `json:"hilbert_code"`
}

// SortLocationsByHilbertCurve orders geographic locations along the 2D Hilbert curve
// to maximize spatial locality for bulk R-Tree page packing.
func SortLocationsByHilbertCurve(locs []HilbertIndexedLocation) []HilbertIndexedLocation {
	out := make([]HilbertIndexedLocation, len(locs))
	for i, l := range locs {
		l.HilbertCode = HilbertLatLonCode(l.Lat, l.Lon)
		out[i] = l
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].HilbertCode == out[j].HilbertCode {
			return out[i].ID < out[j].ID
		}
		return out[i].HilbertCode < out[j].HilbertCode
	})
	return out
}
