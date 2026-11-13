package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/geodb"
)

func buildGeoDBShowcaseHandler() (http.Handler, *geodb.GeoRouter) {
	router := geodb.NewGeoRouter("geodb-showcase-coord")
	router.RegisterNode(geodb.RegionNode{
		NodeID: "eu-frankfurt-primary", Region: "eu-central-1", Zone: geodb.ZoneEUOnly,
		Role: geodb.RolePrimary, Healthy: true, LatencyMs: 12.0, AppliedLSN: 50,
	})
	router.RegisterNode(geodb.RegionNode{
		NodeID: "eu-dublin-replica", Region: "eu-west-1", Zone: geodb.ZoneEUOnly,
		Role: geodb.RoleReplica, Healthy: true, LatencyMs: 3.5, AppliedLSN: 50,
	})
	router.RegisterNode(geodb.RegionNode{
		NodeID: "us-virginia-primary", Region: "us-east-1", Zone: geodb.ZoneUSOnly,
		Role: geodb.RolePrimary, Healthy: true, LatencyMs: 1.5, AppliedLSN: 100,
	})
	router.SetTablePolicy(geodb.TableResidencyPolicy{
		Table:        "eu_ledger_accounts",
		RequiredZone: geodb.ZoneEUOnly,
	})

	mux := http.NewServeMux()
	mux.HandleFunc("POST /route", func(w http.ResponseWriter, r *http.Request) {
		var intent geodb.QueryIntent
		if err := json.NewDecoder(r.Body).Decode(&intent); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		plan, err := router.CompileAndRoute(intent)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		if plan.IsWrite {
			newLSN := plan.SelectedNode.AppliedLSN + 1
			_, tokStr, _ := router.RecordWriteCommit(plan.SelectedNode.NodeID, intent.PartitionKey, newLSN, time.Now().UTC().UnixMilli())
			plan.IssuedCausalToken = tokStr
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(plan)
	})

	return mux, router
}

func main() {
	h, _ := buildGeoDBShowcaseHandler()
	fmt.Println("GeoDB Multi-Region Router Showcase listening on :8097")
	_ = http.ListenAndServe(":8097", h)
}
