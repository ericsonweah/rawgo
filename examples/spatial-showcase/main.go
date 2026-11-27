package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/spatial"
)

func runDemo() (map[string]any, error) {
	rt := spatial.NewRTree(4)
	rt.Insert(spatial.Entry{ID: "zone-alpha", Bounds: spatial.Rect{MinX: 0, MinY: 0, MaxX: 10, MaxY: 10}})
	rt.Insert(spatial.Entry{ID: "zone-beta", Bounds: spatial.Rect{MinX: 20, MinY: 20, MaxX: 30, MaxY: 30}})

	poly := []spatial.Point{{X: 0, Y: 0}, {X: 10, Y: 0}, {X: 10, Y: 10}, {X: 0, Y: 10}}
	clipped := spatial.ClipPolygonSutherlandHodgman(poly, spatial.Rect{MinX: 0, MinY: 0, MaxX: 5, MaxY: 5})
	tris := spatial.TriangulateEarClipping(clipped)

	return map[string]any{
		"nearest":        rt.NearestNeighbors(1, 1, 1)[0].ID,
		"clipped_area":   spatial.PolygonArea(clipped),
		"triangle_count": len(tris),
		"hilbert_sample": spatial.XYToHilbertIndex(128, 256),
	}, nil
}

func main() {
	res, err := runDemo()
	if err != nil {
		fmt.Fprintf(os.Stderr, "spatial-showcase error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(res)
}
