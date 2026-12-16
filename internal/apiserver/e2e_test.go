package apiserver

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Rish3666/ServeEz/internal/api"
	"github.com/Rish3666/ServeEz/internal/audit"
	"github.com/Rish3666/ServeEz/internal/cost"
	"github.com/Rish3666/ServeEz/internal/history"
	"github.com/Rish3666/ServeEz/internal/mcp"
	"github.com/Rish3666/ServeEz/internal/orchestrator"
	"github.com/Rish3666/ServeEz/internal/state"
)

func TestControlPlaneEndToEndSurface(t *testing.T) {
	reg := state.NewRegistry()
	_ = reg.Register(state.Schema{
		Kind: "Node", Version: "v1",
		NewSpec:   func() any { return &api.NodeSpec{} },
		NewStatus: func() any { return &api.NodeStatus{} },
	})
	_ = reg.Register(state.Schema{
		Kind: "Workload", Version: "v1",
		NewSpec:   func() any { return &api.WorkloadSpec{} },
		NewStatus: func() any { return &api.WorkloadStatus{} },
	})
	st := state.NewMemStoreWithRegistry(reg)
	al, err := audit.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	t.Cleanup(func() { _ = al.Close() })

	hist, err := history.Open(":memory:")
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	t.Cleanup(func() { _ = hist.Close() })

	sched := orchestrator.NewScheduler(st)
	reconciler := orchestrator.NewReconciler(st, sched)
	rctx, rcancel := context.WithCancel(context.Background())
	go func() { _ = reconciler.Run(rctx) }()
	t.Cleanup(rcancel)
	<-reconciler.Ready

	srv := New(st, reg, al, sched, "demo-token")
	srv.WithHistory(hist)
	srv.WithCost(cost.NewWithCatalog(cost.PriceCatalog{Offers: []cost.InstanceOffer{
		{Provider: "aws", InstanceType: "m5.xlarge", Region: "us-east-1", VCPU: 4, MemGB: 16, OnDemandPerHr: 0.192, SpotPerHr: 0.0576, Available: true},
		{Provider: "azure", InstanceType: "Standard_D4s_v5", Region: "eastus", VCPU: 4, MemGB: 16, OnDemandPerHr: 0.17, SpotPerHr: 0.051, Available: true},
		{Provider: "gcp", InstanceType: "e2-standard-4", Region: "us-east1", VCPU: 4, MemGB: 16, OnDemandPerHr: 0.134, SpotPerHr: 0.0402, Available: true},
	}}))
	srv.WithMCP(mcp.NewWithPredictor(st, al, srv, srv))
	h := srv.Handler()

	// 1. Register + report node.
	rec := doJSON(t, h, "POST", "/v1/nodes/register", api.RegisterRequest{
		NodeID: "node-1", Token: "demo-token", Runtime: "docker", Provider: "aws",
		Capacity: api.Resources{CPUCores: 8, MemBytes: 16 << 30},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("register: %d %s", rec.Code, rec.Body.String())
	}
	baseAt := time.Now().UTC().Add(-20 * time.Minute)
	for i := 0; i < 14; i++ {
		_ = hist.Record(rctx, "node:node-1", history.Sample{
			At:     baseAt.Add(time.Duration(i) * time.Minute),
			CPU:    float64(30 + i*4),
			MemPct: 45,
		})
	}
	rec = doJSON(t, h, "POST", "/v1/nodes/node-1/report", api.NodeReport{
		NodeID: "node-1", State: "healthy", HealthScore: 90,
		Usage: api.Usage{CPUPercent: 86, MemPercent: 45, DiskPercent: 20},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("report: %d", rec.Code)
	}

	// 2. Deploy workload + wait for reconciler placement.
	rec = doJSON(t, h, "POST", "/v1/workloads", map[string]any{
		"name": "ml-inference",
		"spec": map[string]any{"image": "ghcr.io/servez/ml:1.0", "replicas": 2, "type": "service"},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create workload: %d %s", rec.Code, rec.Body.String())
	}
	waitForScheduled(t, h, "ml-inference")

	// 3. Predict endpoint.
	rec = doJSON(t, h, "GET", "/v1/predict?workload=ml-inference", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("predict: %d %s", rec.Code, rec.Body.String())
	}
	var pred api.PredictResponse
	_ = json.NewDecoder(rec.Body).Decode(&pred)
	if !pred.Available {
		t.Fatalf("expected available forecast, got %+v", pred)
	}

	// 4. Cost comparison endpoint.
	rec = doJSON(t, h, "POST", "/v1/cost/compare", api.CostCompareRequest{VCPU: 4, MemGB: 16})
	if rec.Code != http.StatusOK {
		t.Fatalf("cost compare: %d %s", rec.Code, rec.Body.String())
	}
	var report api.CostReport
	_ = json.NewDecoder(rec.Body).Decode(&report)
	if report.Best == nil || len(report.Providers) != 3 {
		t.Fatalf("unexpected cost report: %+v", report)
	}

	// 5. MCP tools + call.
	rec = doJSON(t, h, "GET", "/v1/mcp/tools", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("mcp tools: %d", rec.Code)
	}
	rec = doJSON(t, h, "POST", "/v1/mcp/call", map[string]any{
		"tool":   "predict.scale",
		"params": map[string]any{"workload": "ml-inference"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("mcp predict.scale: %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSON(t, h, "POST", "/v1/mcp/call", map[string]any{
		"tool": "simulate.action",
		"params": map[string]any{
			"action": map[string]any{"type": "scale", "target": "ml-inference", "parameters": map[string]any{"replicas": 4}},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("mcp call: %d %s", rec.Code, rec.Body.String())
	}

	// 6. Simulate + execute replace (blue-green) + audit.
	rec = doJSON(t, h, "POST", "/v1/simulate", api.SimulationRequest{
		Action:       api.Action{Type: "replace", Target: "workload:ml-inference", Initiator: "ai"},
		SimulateOnly: true,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("simulate: %d", rec.Code)
	}
	rec = doJSON(t, h, "POST", "/v1/execute", api.Action{
		Type: "replace", Target: "workload:ml-inference", Initiator: "ai", Confidence: 0.9,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("execute replace: %d %s", rec.Code, rec.Body.String())
	}
}
