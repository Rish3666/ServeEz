# ServeEz

> **AI-Native Server & Cluster Orchestrator** — *Predict → Plan → Simulate → Execute → Audit*

ServeEz is a lightweight, AI-native alternative to Kubernetes designed around an **AI-as-Pilot** architecture. Instead of bolting AI onto YAML files and text-only CLIs, ServeEz exposes structured JSON state, an MCP tool server, a dry-run simulation sandbox, predictive autoscaling, blue-green pre-warming, and multi-cloud cost arbitrage out of the box.

---

## Why ServeEz?

| Problem in Traditional Orchestrators | ServeEz Solution |
|---|---|
| YAML-heavy & opaque text CLIs | Structured `/v1/state` JSON + typed REST & MCP tool surface |
| Reactive scaling (scales *after* latency spikes) | Statistical trend predictor (`/v1/predict`) + proactive `servez-autoscale` |
| AI actions are unsafe in production | Mandatory simulation sandbox (`/v1/simulate`) + per-action confidence gates + immutable audit log + kill switch |
| Downtime during restarts/upgrades | Predictive duplicate container (`prewarm.Swapper`) blue-green replacement |
| Cloud lock-in & overpaying on VMs | Multi-cloud AWS / Azure / GCP on-demand vs. spot cost comparison (`/v1/cost/compare`) |

---

## Architecture

```
┌──────────────────────────────────────────────────────────┐
│                 Human & AI Interfaces                    │
│   Web GUI (servez-gui)  │  TUI (servez-tui)  │  CLI      │
└────────────┬────────────┴──────────┬─────────┴─────┬─────┘
             │                       │               │
┌────────────▼───────────────────────▼───────────────▼─────┐
│               Control Plane (servez-control)              │
│  Object Store (SQLite) · Scheduler/Reconciler · Audit    │
│  Simulator · Predictor · Cost Engine · MCP Server        │
└────────────┬───────────────────────────────┬─────────────┘
             │                               │
┌────────────▼───────────┐     ┌─────────────▼─────────────┐
│  Autoscale Loop        │     │  Node Agents (servez-agent)│
│  (servez-autoscale)    │     │  Metrics · Docker · Swap   │
└────────────────────────┘     └───────────────────────────┘
```

### Key Components
- **`cmd/servez-control`** — Control plane daemon (SQLite object store with optimistic concurrency, bin-packing scheduler & reconciler, immutable audit log, MCP server, Tier 1/2 simulation sandbox, predictive engine, live/fallback cost engine).
- **`cmd/servez-gui`** — Embedded single-page web dashboard ("Calm Instrumentation") with Cluster Overview, Nodes, Workloads, Multi-Cloud Cost Comparison, Alerts, and interactive AI Control (`Simulate first` + `Execute`).
- **`cmd/servez-tui`** — Terminal dashboard built with Bubble Tea (`cluster`, `services`, `status`, `alerts`, and interactive `chat` pane).
- **`cmd/servez`** — CLI (`init`, `join`, `token`, `status`, `deploy`, `scale`, `cost`).
- **`cmd/servez-agent`** — Lightweight per-node agent collecting host metrics and managing container lifecycle + blue-green warm-clone swaps (`internal/prewarm`).
- **`cmd/servez-autoscale`** — Standing control loop polling `/v1/predict`, running `/v1/simulate`, and executing confidence-gated scaling.

---

## Quick Start (1-Command Hackathon Demo)

Launch a seeded 3-node hybrid cluster (`aws-us-east-1`, `gcp-us-east1`, `local-baremetal-01`) with live telemetry, predictive alerts, cost comparison, and the Web GUI:

```bash
chmod +x scripts/demo.sh
./scripts/demo.sh
```

Then open **http://localhost:8080** in your browser.

### Demo Walkthrough
1. **Dashboard (`Overview`)**: Inspect the 3 hybrid nodes (`aws`, `gcp`, `bare_metal`), live CPU/mem telemetry, active alerts on `gcp-us-east1`, audit activity, and estimated monthly cost.
2. **Cost (`Cost Comparison`)**: Compare AWS, Azure, and GCP on-demand vs. spot pricing for any vCPU / RAM / hours profile (live public Azure/AWS feeds with 2026 baseline fallback).
3. **AI Control**:
   - Type `predict ml-inference` → fetches real 15m / 1h CPU forecast from `/v1/predict` and proposes scaling.
   - Click **Simulate first** → dry-runs via `/v1/simulate` (risk score & confidence).
   - Click **Execute** → dispatches confidence-gated action via `/v1/execute` and logs to `/v1/audit`.
   - Try `replace api-gateway` → triggers zero-downtime blue-green pre-warm swap.
4. **CLI & TUI** (in a second terminal while the demo runs):
   ```bash
   go run ./cmd/servez status
   go run ./cmd/servez cost --vcpu=4 --mem-gb=16
   go run ./cmd/servez-tui --url=http://localhost:8443
   ```

---

## Development & Verification

```bash
go build ./...
go vet ./...
go test ./... -count=1
```

For full design notes and roadmap, see [`ServeEz_plan/Index.md`](ServeEz_plan/Index.md) and [`ServeEz_plan/Business/Roadmap.md`](ServeEz_plan/Business/Roadmap.md).
