package mvc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/ericsonweah/rawgo/primitives/geodb"
	rawhttp "github.com/ericsonweah/rawgo/primitives/http"
	"github.com/ericsonweah/rawgo/primitives/sharding"
	rawsql "github.com/ericsonweah/rawgo/primitives/sql"
)

// GeoDBManager integrates the standalone Multi-Region Geo-Distributed SQL/Document
// Partition Placement & Read-Replica Router (`github.com/ericsonweah/rawgo/primitives/geodb`)
// with `app.Sharding` (`github.com/ericsonweah/rawgo/primitives/sharding`) and `app.SQL` (`github.com/ericsonweah/rawgo/primitives/sql`).
type GeoDBManager struct {
	app           *App
	Router        *geodb.GeoRouter
	SovereignRing *sharding.SovereignRingRouter
	SQLGuard      *rawsql.GeoResidencyQueryGuard
}

func (a *App) configureGeoDBIntegration() error {
	router := geodb.NewGeoRouter("mvc-geodb-coord")
	// Default multi-region topology across EU-ONLY and US-ONLY sovereignty zones
	router.RegisterNode(geodb.RegionNode{
		NodeID: "eu-frankfurt-primary", Region: "eu-central-1", Zone: geodb.ZoneEUOnly,
		Role: geodb.RolePrimary, Healthy: true, LatencyMs: 12.0, AppliedLSN: 100,
	})
	router.RegisterNode(geodb.RegionNode{
		NodeID: "eu-dublin-replica", Region: "eu-west-1", Zone: geodb.ZoneEUOnly,
		Role: geodb.RoleReplica, Healthy: true, LatencyMs: 4.0, AppliedLSN: 100,
	})
	router.RegisterNode(geodb.RegionNode{
		NodeID: "us-virginia-primary", Region: "us-east-1", Zone: geodb.ZoneUSOnly,
		Role: geodb.RolePrimary, Healthy: true, LatencyMs: 2.0, AppliedLSN: 200,
	})
	router.RegisterNode(geodb.RegionNode{
		NodeID: "us-oregon-replica", Region: "us-west-2", Zone: geodb.ZoneUSOnly,
		Role: geodb.RoleReplica, Healthy: true, LatencyMs: 6.5, AppliedLSN: 200,
	})

	sovRing := sharding.NewSovereignRingRouter(64)
	sovRing.RegisterZoneNode("EU-ONLY", "eu-frankfurt-primary")
	sovRing.RegisterZoneNode("EU-ONLY", "eu-dublin-replica")
	sovRing.RegisterZoneNode("US-ONLY", "us-virginia-primary")
	sovRing.RegisterZoneNode("US-ONLY", "us-oregon-replica")

	sqlGuard := rawsql.NewGeoResidencyQueryGuard()

	mgr := &GeoDBManager{
		app:           a,
		Router:        router,
		SovereignRing: sovRing,
		SQLGuard:      sqlGuard,
	}
	a.GeoDB = mgr
	mgr.registerRoutes()
	mgr.registerOperations()
	return nil
}

// PinTableSovereignty pins a table to a sovereignty zone in both the GeoRouter and SQLGuard.
func (m *GeoDBManager) PinTableSovereignty(table string, zone geodb.SovereigntyZone) {
	m.Router.SetTablePolicy(geodb.TableResidencyPolicy{
		Table:                      table,
		RequiredZone:               zone,
		AllowCrossZoneReadReplicas: false,
	})
	m.SQLGuard.PinTableZone(table, string(zone))
}

func (m *GeoDBManager) registerRoutes() {
	if m.app == nil || m.app.Router == nil {
		return
	}

	m.app.Router.Post("/api/geodb/policy", func(w http.ResponseWriter, r *http.Request) {
		var pol geodb.TableResidencyPolicy
		if err := json.NewDecoder(r.Body).Decode(&pol); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		m.PinTableSovereignty(pol.Table, pol.RequiredZone)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"policy": pol,
		})
	})

	m.app.Router.Post("/api/geodb/route", func(w http.ResponseWriter, r *http.Request) {
		var intent geodb.QueryIntent
		if err := json.NewDecoder(r.Body).Decode(&intent); err != nil {
			_ = rawhttp.JSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		plan, err := m.Router.CompileAndRoute(intent)
		if err != nil {
			_ = rawhttp.JSON(w, http.StatusForbidden, map[string]any{
				"ok":    false,
				"error": err.Error(),
			})
			return
		}
		// Verify SQL residency guard compilation and shard placement in the enforced zone
		sqlCompiled, sqlErr := m.SQLGuard.CompileSovereignSQL(intent.Table, string(plan.EnforcedZone), plan.SelectedNode.AppliedLSN, intent.SQL)
		if sqlErr != nil {
			_ = rawhttp.JSON(w, http.StatusForbidden, map[string]any{
				"ok":    false,
				"error": sqlErr.Error(),
			})
			return
		}
		plan.CompiledSQL = sqlCompiled
		if plan.IsWrite {
			newLSN := plan.SelectedNode.AppliedLSN + 1
			_, tokStr, _ := m.Router.RecordWriteCommit(plan.SelectedNode.NodeID, intent.PartitionKey, newLSN, time.Now().UTC().UnixMilli())
			plan.IssuedCausalToken = tokStr
		}
		shardPrimary, shardReplicas, _ := m.SovereignRing.LocateSovereignShard(string(plan.EnforcedZone), intent.PartitionKey, 1)
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"ok":             true,
			"plan":           plan,
			"shard_primary":  shardPrimary,
			"shard_replicas": shardReplicas,
		})
	})

	m.app.Router.Get("/_rawgo/geodb/status", func(w http.ResponseWriter, r *http.Request) {
		_ = rawhttp.JSON(w, http.StatusOK, map[string]any{
			"primitive": "github.com/ericsonweah/rawgo/primitives/geodb",
			"nodes":     m.Router.Nodes(),
		})
	})
}

func (m *GeoDBManager) registerOperations() {
	if m.app == nil {
		return
	}
	m.app.RegisterOperation("geodb.route", func(_ context.Context, _ *App, input map[string]any) (any, error) {
		intent := geodb.QueryIntent{
			SQL:          fmt.Sprint(input["sql"]),
			Table:        fmt.Sprint(input["table"]),
			PartitionKey: fmt.Sprint(input["partition_key"]),
			RequiredZone: geodb.SovereigntyZone(fmt.Sprint(input["required_zone"])),
			CausalToken:  fmt.Sprint(input["causal_token"]),
		}
		if intent.RequiredZone == "<nil>" {
			intent.RequiredZone = ""
		}
		if intent.CausalToken == "<nil>" {
			intent.CausalToken = ""
		}
		return m.Router.CompileAndRoute(intent)
	})
}
