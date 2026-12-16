package main

import (
	"context"
	"log/slog"
	"math"
	"time"

	"github.com/Rish3666/ServeEz/internal/api"
	"github.com/Rish3666/ServeEz/internal/audit"
	"github.com/Rish3666/ServeEz/internal/history"
	"github.com/Rish3666/ServeEz/internal/state"
)

// seedDemo populates a realistic 3-node hybrid cluster with workloads,
// forecast history, and audit activity, then keeps node telemetry ticking so
// the GUI and TUI show live updates during a presentation.
func seedDemo(ctx context.Context, st state.Store, al audit.Log, hist *history.Store) {
	now := time.Now().UTC()

	nodes := []struct {
		name     string
		provider string
		cpuCores float64
		memGB    uint64
		state    string
		health   int
		cpuPct   float64
		memPct   float64
		diskPct  float64
		rxBps    uint64
		pred     *api.Prediction
	}{
		{
			name: "aws-us-east-1", provider: "aws", cpuCores: 8, memGB: 32,
			state: "healthy", health: 94, cpuPct: 38.4, memPct: 52.0, diskPct: 31.0, rxBps: 18 * 1024 * 1024,
		},
		{
			name: "gcp-us-east1", provider: "gcp", cpuCores: 4, memGB: 16,
			state: "degraded", health: 68, cpuPct: 86.2, memPct: 79.5, diskPct: 44.0, rxBps: 42 * 1024 * 1024,
			pred: &api.Prediction{FailureProbability24h: 0.46, PredictedIssue: "CPU trending >92% in 15m — scale ml-inference"},
		},
		{
			name: "local-baremetal-01", provider: "bare_metal", cpuCores: 16, memGB: 64,
			state: "healthy", health: 97, cpuPct: 24.8, memPct: 41.2, diskPct: 19.0, rxBps: 9 * 1024 * 1024,
		},
	}

	for _, n := range nodes {
		obj := &api.Object{
			Kind: "Node", SchemaVersion: "v1", Namespace: "default", Name: n.name,
			Spec: &api.NodeSpec{
				Provider: n.provider,
				Runtime:  "docker",
				Labels:   map[string]string{"tier": "demo", "provider": n.provider},
				Capacity: api.Resources{
					CPUCores:  n.cpuCores,
					MemBytes:  n.memGB << 30,
					DiskBytes: 500 << 30,
				},
			},
			Status: &api.NodeStatus{
				State:       n.state,
				HealthScore: n.health,
				Resources: api.Usage{
					CPUPercent:  n.cpuPct,
					MemPercent:  n.memPct,
					DiskPercent: n.diskPct,
					NetRxBps:    n.rxBps,
					NetTxBps:    n.rxBps / 2,
				},
				LastSeen:   now,
				Prediction: n.pred,
			},
		}
		if _, err := st.Create(ctx, obj); err != nil {
			slog.Warn("demo seed node", "node", n.name, "err", err)
		}
	}

	// Seed rising time-series CPU history on gcp-us-east1 so /v1/predict
	// immediately produces a confident scale-up forecast.
	if hist != nil {
		for i := 0; i < 16; i++ {
			_ = hist.Record(ctx, "node:gcp-us-east1", history.Sample{
				At:     now.Add(time.Duration(i-15) * time.Minute),
				CPU:    46.0 + float64(i)*2.6,
				MemPct: 60.0 + float64(i)*1.2,
			})
			_ = hist.Record(ctx, "node:aws-us-east-1", history.Sample{
				At:     now.Add(time.Duration(i-15) * time.Minute),
				CPU:    34.0 + math.Sin(float64(i))*3.0,
				MemPct: 50.0,
			})
		}
	}

	workloads := []struct {
		name     string
		image    string
		replicas int
		node     string
		strategy string
		state    string
		cpuCores float64
		memMB    uint64
	}{
		{"api-gateway", "ghcr.io/servez/gateway:2.1.0", 3, "aws-us-east-1", "blue_green", "running", 1.0, 512},
		{"ml-inference", "ghcr.io/servez/predictor:1.4.2", 2, "gcp-us-east1", "rolling", "degraded", 2.0, 2048},
		{"payments-svc", "ghcr.io/servez/payments:3.0.1", 2, "aws-us-east-1", "blue_green", "running", 1.0, 1024},
		{"auth-worker", "ghcr.io/servez/auth:1.9.0", 4, "local-baremetal-01", "rolling", "running", 0.5, 256},
	}

	for _, w := range workloads {
		obj := &api.Object{
			Kind: "Workload", SchemaVersion: "v1", Namespace: "default", Name: w.name,
			Spec: &api.WorkloadSpec{
				Image:         w.image,
				Replicas:      w.replicas,
				Type:          "service",
				RestartPolicy: "always",
				Strategy:      w.strategy,
				Resources: &api.Resources{
					CPUCores: w.cpuCores,
					MemBytes: w.memMB << 20,
				},
			},
			Status: &api.WorkloadStatus{
				State:           w.state,
				DesiredReplicas: w.replicas,
				RunningReplicas: w.replicas,
				AssignedNode:    w.node,
			},
		}
		if _, err := st.Create(ctx, obj); err != nil {
			slog.Warn("demo seed workload", "workload", w.name, "err", err)
		}
	}

	if al != nil {
		_, _ = al.Append(ctx, &api.AuditEntry{
			Initiator: "node:aws-us-east-1", ActionType: "node_register", Target: "aws-us-east-1", Status: "completed",
		})
		_, _ = al.Append(ctx, &api.AuditEntry{
			Initiator: "ai-agent:predictor", ActionType: "simulate", Target: "ml-inference", Confidence: 0.91, Status: "completed",
		})
		_, _ = al.Append(ctx, &api.AuditEntry{
			Initiator: "human:cli", ActionType: "replace", Target: "api-gateway", Confidence: 0.90, Status: "completed",
		})
	}

	go runDemoTelemetry(ctx, st, hist)
}

func runDemoTelemetry(ctx context.Context, st state.Store, hist *history.Store) {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	step := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			step++
			now := time.Now().UTC()
			for _, name := range []string{"aws-us-east-1", "gcp-us-east1", "local-baremetal-01"} {
				obj, err := st.Get(ctx, "Node", "default", name)
				if err != nil {
					continue
				}
				ns, ok := obj.Status.(*api.NodeStatus)
				if !ok || ns == nil {
					continue
				}
				delta := math.Sin(float64(step)+float64(len(name))) * 1.8
				ns.Resources.CPUPercent = clampPct(ns.Resources.CPUPercent + delta)
				ns.LastSeen = now
				obj.Status = ns
				_, _ = st.Update(ctx, obj)
				if hist != nil {
					_ = hist.Record(ctx, "node:"+name, history.Sample{
						At:     now,
						CPU:    ns.Resources.CPUPercent,
						MemPct: ns.Resources.MemPercent,
					})
				}
			}
		}
	}
}

func clampPct(v float64) float64 {
	if v < 5 {
		return 5
	}
	if v > 96 {
		return 96
	}
	return v
}
