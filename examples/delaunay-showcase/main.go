package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/ericsonweah/rawgo/primitives/delaunay"
)

func runReport() (map[string]any, error) {
	pts := []delaunay.Point2D{
		{X: 0, Y: 0, ID: "sw"},
		{X: 10, Y: 0, ID: "se"},
		{X: 10, Y: 10, ID: "ne"},
		{X: 0, Y: 10, ID: "nw"},
		{X: 4, Y: 6, ID: "center"},
	}

	tri, err := delaunay.TriangulateBowyerWatson(pts)
	if err != nil {
		return nil, err
	}

	inHull := delaunay.PointInPolygon(delaunay.Point2D{X: 5, Y: 5}, tri.ConvexHull.Vertices)

	return map[string]any{
		"subsystem":       "delaunay",
		"triangulation":   tri,
		"center_in_hull":  inHull,
	}, nil
}

func main() {
	rep, err := runReport()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}
