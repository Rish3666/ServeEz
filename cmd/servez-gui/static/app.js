/* ServeEz GUI — single-page dashboard.
   Polls the control plane via the /v1/* proxy, renders the six views
   (Overview, Nodes, Workloads, Cost, Alerts, AI Control). Dependency-free. */

(function () {
  "use strict";

  var POLL_MS = 3000;
  var state = { objects: [], nodes: [], workloads: [], audit: [] };
  var activeView = "overview";
  var lastCost = null;
  var searchQuery = "";
  var proposedAction = null;

  /* ---------- helpers ---------- */

  function $(id) { return document.getElementById(id); }

  function esc(s) {
    return String(s == null ? "" : s).replace(/[&<>"']/g, function (c) {
      return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c];
    });
  }

  function fmtBytes(b) {
    if (!b) return "0 B";
    var gb = b / (1024 * 1024 * 1024);
    if (gb >= 1) return gb.toFixed(1) + " GB";
    var mb = b / (1024 * 1024);
    if (mb >= 1) return mb.toFixed(0) + " MB";
    return Math.round(b / 1024) + " KB";
  }

  function fmtNet(b) {
    if (!b) return "0 B/s";
    if (b >= 1024 * 1024) return (b / (1024 * 1024)).toFixed(1) + " MB/s";
    return Math.round(b / 1024) + " KB/s";
  }

  function timeAgo(t) {
    if (!t) return "";
    var ms = Date.parse(t);
    if (isNaN(ms)) return "";
    var s = Math.floor((Date.now() - ms) / 1000);
    if (s < 60) return "just now";
    if (s < 3600) return Math.floor(s / 60) + "m ago";
    if (s < 86400) return Math.floor(s / 3600) + "h ago";
    return Math.floor(s / 86400) + "d ago";
  }

  function nodeName(n) { return n.name || n.Name || "unknown"; }
  function nodeSpec(n) { return n.spec || n.Spec || {}; }
  function nodeStatus(n) { return n.status || n.Status || {}; }
  function nodeUsage(st) { return st.resources || st.Resources || {}; }
  function nodeCapacity(sp) { return sp.capacity || sp.Capacity || {}; }

  function nodeMemUsed(us, cap) {
    if (us.mem_used_bytes != null) return us.mem_used_bytes;
    if (us.MemUsedBytes != null) return us.MemUsedBytes;
    var total = cap.mem_bytes || cap.MemBytes || 0;
    var pct = us.mem_pct != null ? us.mem_pct : us.MemPercent;
    if (total > 0 && pct != null) return total * pct / 100;
    return 0;
  }

  function cpuOf(us) {
    return us.cpu_pct != null ? us.cpu_pct : us.CPUPercent;
  }

  function memPctOf(us) {
    return us.mem_pct != null ? us.mem_pct : us.MemPercent;
  }

  function diskPctOf(us) {
    return us.disk_pct != null ? us.disk_pct : us.DiskPercent;
  }

  function netRxOf(us) {
    return us.net_rx_bps != null ? us.net_rx_bps : (us.NetRxBps || 0);
  }

  function nodeStateColor(st) {
    st = (st || "pending").toLowerCase();
    if (st === "healthy" || st === "running") return "ok";
    if (st === "degraded" || st === "cordoned" || st === "pending") return "warn";
    if (st === "unhealthy" || st === "disconnected" || st === "down") return "bad";
    return "neutral";
  }

  function workloadState(w) {
    var wst = w && (w.status || w.Status) || {};
    var st = (wst.state || wst.State || "").toLowerCase();
    if (st === "running" || st === "healthy" || st === "scheduled") return { cls: "ok", label: st === "scheduled" ? "Scheduled" : "Running" };
    if (st === "degraded") return { cls: "warn", label: "Degraded" };
    if (st === "scaled") return { cls: "neutral", label: "Scaled" };
    if (st === "unschedulable" || st === "unhealthy") return { cls: "bad", label: st === "unschedulable" ? "Unschedulable" : "Unhealthy" };
    if (st === "declared" || st === "pending") return { cls: "neutral", label: "Pending" };
    return { cls: "neutral", label: st ? st : "Unknown" };
  }

  function matchesSearch(text) {
    if (!searchQuery) return true;
    return String(text || "").toLowerCase().indexOf(searchQuery) >= 0;
  }

  function splitObjects() {
    state.nodes = [];
    state.workloads = [];
    (state.objects || []).forEach(function (o) {
      if (!o) return;
      var kind = (o.kind || o.Kind || "").toLowerCase();
      if (kind === "node") state.nodes.push(o);
      else if (kind === "workload" || kind === "service") state.workloads.push(o);
    });
    state.nodes.sort(function (a, b) { return nodeName(a).localeCompare(nodeName(b)); });
    state.workloads.sort(function (a, b) { return nodeName(a).localeCompare(nodeName(b)); });
  }

  /* ---------- data fetch ---------- */

  function fetchJSON(url, opts) {
    return fetch(url, opts || {}).then(function (r) {
      return r.text().then(function (txt) {
        var data = null;
        try { data = txt ? JSON.parse(txt) : {}; } catch (_) { data = { error: txt }; }
        if (!r.ok) {
          throw new Error((data && data.error) || ("HTTP " + r.status));
        }
        return data;
      });
    });
  }

  function formatAuditText(e) {
    if (e.description) return e.description;
    var parts = [];
    if (e.action_type || e.action) parts.push(e.action_type || e.action);
    if (e.target) parts.push(e.target);
    if (e.status) parts.push("[" + e.status + "]");
    return parts.join(" ") || "event";
  }

  function refreshState() {
    return fetchJSON("/v1/state")
      .then(function (data) {
        state.objects = data.objects || [];
        if (data.control_url && !cnUrlEdited) {
          $("cn-control-url").value = data.control_url;
        }
        splitObjects();
        return fetchJSON("/v1/audit").then(function (audit) {
          var entries = audit.entries || [];
          state.audit = entries.slice().reverse().map(function (e) {
            return { text: formatAuditText(e), time: e.timestamp || e.created_at || "" };
          });
        }).catch(function () {
          state.audit = [];
        });
      })
      .catch(function () {
        state.objects = [];
        splitObjects();
      });
  }

  function refreshOverviewCost() {
    if (lastCost) return;
    fetchJSON("/v1/cost/compare", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ vcpu: 4, mem_gb: 16, runtime_pct: 100 })
    }).then(function (report) {
      if (report && report.best) {
        lastCost = report;
        $("ov-cost").textContent = "$" + report.best.est_monthly.toFixed(0) + "/mo";
        $("ov-cost-sub").textContent = report.best.provider.toUpperCase() + " " + report.best.instance_type + " (" + report.best.recommended + ")";
      }
    }).catch(function () {});
  }

  /* ---------- overview ---------- */

  function renderOverview() {
    var healthy = 0, total = state.nodes.length;
    state.nodes.forEach(function (n) {
      var st = (nodeStatus(n).state || nodeStatus(n).State || "").toLowerCase();
      if (st === "healthy" || st === "running") healthy++;
    });
    $("ov-nodes").textContent = total;
    $("ov-nodes-sub").textContent = total === 0 ? "waiting for agents…" :
      (healthy === total ? "all healthy" : healthy + "/" + total + " healthy");
    $("ov-workloads").textContent = state.workloads.length;
    var runningWl = state.workloads.filter(function (w) {
      var s = (nodeStatus(w).state || nodeStatus(w).State || "").toLowerCase();
      return s === "running" || s === "scheduled";
    }).length;
    $("ov-workloads-sub").textContent = state.workloads.length === 0 ? "0 workloads" : runningWl + "/" + state.workloads.length + " active";

    var grid = $("node-grid");
    if (state.nodes.length === 0) {
      grid.innerHTML = '<div class="empty"><i>No nodes registered. Start agents with servez-agent or run --demo.</i></div>';
    } else {
      grid.innerHTML = state.nodes.map(function (n) {
        var st = nodeStatus(n);
        var us = nodeUsage(st);
        var sp = nodeSpec(n);
        var cap = nodeCapacity(sp);
        var stateStr = st.state || st.State || "pending";
        var cls = nodeStateColor(stateStr);
        var hot = cls === "warn" || cls === "bad";
        var role = sp.provider || sp.Provider || "local";
        var cpu = cpuOf(us);
        var memTotal = cap.mem_bytes || cap.MemBytes || 0;
        var memUsed = nodeMemUsed(us, cap);
        var memPct = memPctOf(us);
        var memText = memTotal > 0 ? fmtBytes(memUsed) + " / " + fmtBytes(memTotal) : (memPct != null ? memPct.toFixed(0) + "%" : "—");
        return '<div class="node-tile' + (hot ? " hot" : "") + '">' +
          '<span class="dot ' + cls + ' status-dot"></span>' +
          '<span class="name">' + esc(nodeName(n)) + '</span>' +
          '<span class="role">' + esc(role) + '</span>' +
          '<div class="rows">' +
          '<div class="row"><span class="k">cpu</span><span class="v">' + (cpu != null ? cpu.toFixed(1) + "%" : "—") + '</span></div>' +
          '<div class="row"><span class="k">mem</span><span class="v">' + memText + '</span></div>' +
          '<div class="row"><span class="k">net</span><span class="v">' + fmtNet(netRxOf(us)) + '</span></div>' +
          '</div></div>';
      }).join("");
    }

    renderActivity();
    renderMiniAlerts();
  }

  function renderActivity() {
    var list = state.audit.slice(0, 5);
    if (list.length === 0) {
      $("activity-list").innerHTML = '<li class="empty"><i>No activity yet</i></li>';
      return;
    }
    $("activity-list").innerHTML = list.map(function (e) {
      return '<li><span class="mono" style="font-size:12px;">' + esc(e.text) + '</span>' +
        '<span class="time">' + timeAgo(e.time) + '</span></li>';
    }).join("");
  }

  function renderMiniAlerts() {
    var alerts = buildAlerts().filter(function (a) { return a.active; });
    if (alerts.length === 0) {
      $("alert-list").innerHTML = '<li class="empty"><i>No active alerts</i></li>';
      return;
    }
    $("alert-list").innerHTML = alerts.slice(0, 3).map(function (a) {
      return '<li>' +
        '<span style="display:flex;align-items:center;gap:8px;">' +
        '<span class="dot ' + a.cls + '"></span>' +
        '<span class="mono" style="font-size:12px;color:' + (a.cls === "warn" ? "var(--tertiary)" : "var(--error)") + ';">' + esc(a.title) + '</span>' +
        '</span><span class="time">' + esc(a.sev) + '</span></li>';
    }).join("");
  }

  /* ---------- nodes ---------- */

  function renderNodes(filter) {
    filter = filter || getFilter("filter");
    var rows = state.nodes.filter(function (n) {
      var st = nodeStatus(n);
      var stateStr = (st.state || st.State || "pending").toLowerCase();
      if (filter && filter !== "all" && stateStr !== filter) return false;
      var sp = nodeSpec(n);
      return matchesSearch(nodeName(n) + " " + (sp.provider || sp.Provider || "") + " " + stateStr);
    });
    var tbody = $("nodes-table-body");
    if (rows.length === 0) {
      tbody.innerHTML = '<tr><td colspan="8" class="empty"><i>No nodes' + (filter !== "all" || searchQuery ? " matching filter" : " registered") + '.</i></td></tr>';
      return;
    }
    tbody.innerHTML = rows.map(function (n) {
      var st = nodeStatus(n);
      var us = nodeUsage(st);
      var sp = nodeSpec(n);
      var cap = nodeCapacity(sp);
      var stateStr = st.state || st.State || "pending";
      var cpu = cpuOf(us);
      var memTotal = cap.mem_bytes || cap.MemBytes || 0;
      var memUsed = nodeMemUsed(us, cap);
      var memPct = memPctOf(us);
      var disk = diskPctOf(us);
      var memText = memTotal > 0 ? fmtBytes(memUsed) + " / " + fmtBytes(memTotal) : (memPct != null ? memPct.toFixed(0) + "%" : "—");
      return '<tr>' +
        '<td class="mono">' + esc(nodeName(n)) + '</td>' +
        '<td class="muted">' + esc(sp.provider || sp.Provider || "local") + '</td>' +
        '<td><span class="chip ' + nodeStateColor(stateStr) + '"><span class="dot"></span>' + esc(stateStr) + '</span></td>' +
        '<td class="num">' + (cpu != null ? cpu.toFixed(1) + "%" : "—") + '</td>' +
        '<td class="num">' + memText + '</td>' +
        '<td class="num">' + (disk != null ? disk.toFixed(0) + "%" : "—") + '</td>' +
        '<td class="num">' + fmtNet(netRxOf(us)) + '</td>' +
        '<td class="muted">' + timeAgo(st.last_seen || st.LastSeen) + '</td>' +
        '</tr>';
    }).join("");
  }

  /* ---------- services ---------- */

  function renderServices(filter) {
    filter = filter || "all";
    var rows = state.workloads.filter(function (w) {
      var wst = nodeStatus(w);
      var sp = nodeSpec(w);
      var st = (wst.state || wst.State || "").toLowerCase();
      if (filter === "running" && st !== "running" && st !== "healthy" && st !== "scheduled") return false;
      if (filter === "degraded" && st !== "degraded" && st !== "unschedulable") return false;
      if (filter === "scaled" && st !== "scaled") return false;
      return matchesSearch(nodeName(w) + " " + (sp.image || sp.Image || "") + " " + (wst.assigned_node || ""));
    });
    var tbody = $("services-table-body");
    if (rows.length === 0) {
      tbody.innerHTML = '<tr><td colspan="7" class="empty"><i>No workloads' + (filter !== "all" || searchQuery ? " matching filter" : "") + '.</i></td></tr>';
      return;
    }
    tbody.innerHTML = rows.map(function (w) {
      var st = workloadState(w);
      var spec = nodeSpec(w);
      var wst = nodeStatus(w);
      var us = nodeUsage(wst);
      var node = wst.assigned_node || wst.node || wst.Node || wst.AssignedNode || "—";
      var repl = spec.replicas != null ? spec.replicas : (spec.Replicas != null ? spec.Replicas : "—");
      var reqRes = spec.resources || {};
      var cpu = cpuOf(us);
      var cpuText = cpu != null ? cpu.toFixed(1) + "%" : (reqRes.cpu_cores ? reqRes.cpu_cores + " cores" : "—");
      var memBytes = us.mem_used_bytes || us.MemUsedBytes || reqRes.mem_bytes || 0;
      return '<tr>' +
        '<td class="mono">' + esc(nodeName(w)) + '</td>' +
        '<td class="mono muted" style="font-size:12px;">' + esc(spec.image || spec.Image || "—") + '</td>' +
        '<td class="num">' + repl + '</td>' +
        '<td class="mono muted">' + esc(node) + '</td>' +
        '<td class="num">' + cpuText + '</td>' +
        '<td class="num">' + (memBytes ? fmtBytes(memBytes) : "—") + '</td>' +
        '<td><span class="chip ' + st.cls + '"><span class="dot"></span>' + esc(st.label) + '</span></td>' +
        '</tr>';
    }).join("");
  }

  /* ---------- cost ---------- */

  function renderCostReport(report) {
    lastCost = report;
    var prov = report.providers || [];
    $("cost-best-provider").textContent = report.best ? report.best.provider.toUpperCase() : "—";
    $("cost-best-monthly").textContent = report.best ? "$" + report.best.est_monthly.toFixed(2) : "—";
    $("cost-providers").textContent = prov.map(function (p) { return p.provider.toUpperCase(); }).join(" · ") || "—";
    var spot = report.best && (report.best.on_demand_per_mo - report.best.est_monthly) || 0;
    $("cost-spot-savings").textContent = report.best ? "$" + spot.toFixed(2) + "/mo" : "—";
    $("cost-table-title").textContent = "Instances (" + (report.request ? report.request.vcpu + " vCPU, " + report.request.mem_gb + "GB" : "") + ")";

    if (report.best) {
      $("ov-cost").textContent = "$" + report.best.est_monthly.toFixed(0) + "/mo";
      $("ov-cost-sub").textContent = report.best.provider.toUpperCase() + " " + report.best.instance_type + " (" + report.best.recommended + ")";
    }

    var tbody = $("cost-table-body");
    if (prov.length === 0) {
      tbody.innerHTML = '<tr><td colspan="7" class="empty"><i>No offers matched that shape.</i></td></tr>';
      return;
    }
    tbody.innerHTML = prov.map(function (p) {
      var best = report.best && report.best.provider === p.provider;
      var saving = p.on_demand_per_mo > 0 ? Math.round((1 - p.est_monthly / p.on_demand_per_mo) * 100) : 0;
      var rec;
      if (best) rec = '<span class="chip rec">★ Recommended</span>';
      else if (p.recommended === "spot") rec = '<span class="chip neutral">Spot</span>';
      else rec = '<span class="chip neutral">' + esc(p.recommended || "—") + '</span>';
      return '<tr' + (best ? ' class="hl"' : '') + '>' +
        '<td style="font-weight:600;">' + esc(p.provider.toUpperCase()) + '</td>' +
        '<td class="mono muted">' + esc(p.instance_type) + '</td>' +
        '<td class="muted">' + esc(p.region) + '</td>' +
        '<td class="num">$' + p.on_demand_per_mo.toFixed(2) + '</td>' +
        '<td class="num' + (best ? '" style="color:var(--primary-hi);font-weight:700;' : '') + '">' +
        (p.spot_per_mo > 0 ? "$" + p.spot_per_mo.toFixed(2) : '<span class="muted">N/A*</span>') + '</td>' +
        '<td class="num" style="color:var(--secondary);">' + saving + '%</td>' +
        '<td style="text-align:center;">' + rec + '</td>' +
        '</tr>';
    }).join("");
  }

  function runCostCompare() {
    var vcpu = parseInt($("cost-vcpu").value, 10) || 4;
    var mem = parseInt($("cost-mem").value, 10) || 16;
    var hours = parseInt($("cost-hours").value, 10) || 730;
    var runtime = Math.min(100, Math.max(1, Math.round(hours / 730 * 100)));
    $("cost-table-body").innerHTML = '<tr><td colspan="7" class="empty"><i>Comparing AWS · GCP · Azure…</i></td></tr>';
    fetchJSON("/v1/cost/compare", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ vcpu: vcpu, mem_gb: mem, runtime_pct: runtime })
    }).then(function (report) {
      renderCostReport(report);
    }).catch(function (e) {
      $("cost-table-body").innerHTML = '<tr><td colspan="7" class="empty"><i>Compare failed: ' + esc(e.message) + '</i></td></tr>';
    });
  }

  /* ---------- alerts ---------- */

  function buildAlerts() {
    var out = [];
    state.nodes.forEach(function (n) {
      var name = nodeName(n);
      var st = nodeStatus(n);
      var us = nodeUsage(st);
      var stateStr = (st.state || st.State || "").toLowerCase();
      var lastSeen = st.last_seen || st.LastSeen;
      var cpu = cpuOf(us);
      var mem = memPctOf(us);
      if (stateStr === "degraded" || (cpu != null && cpu >= 85)) {
        out.push({
          sev: "Warning", cls: "warn", active: true,
          title: name + (cpu != null ? " cpu at " + cpu.toFixed(1) + "%" : " degraded"),
          detail: "state=" + stateStr + (cpu != null ? " · cpu " + cpu.toFixed(1) + "%" : ""),
          time: lastSeen
        });
      }
      if (mem != null && mem >= 85) {
        out.push({
          sev: "Warning", cls: "warn", active: true,
          title: name + " memory at " + mem.toFixed(0) + "%",
          detail: "memory pressure · trend rising",
          time: lastSeen
        });
      }
      if (st.prediction && st.prediction.failure_probability_24h >= 0.4) {
        out.push({
          sev: "Warning", cls: "warn", active: true,
          title: name + " predicted risk (" + Math.round(st.prediction.failure_probability_24h * 100) + "% / 24h)",
          detail: st.prediction.predicted_issue || "predictive anomaly detected",
          time: lastSeen
        });
      }
      if (stateStr === "unhealthy" || stateStr === "disconnected" || stateStr === "down") {
        out.push({
          sev: "Critical", cls: "bad", active: true,
          title: name + " unreachable",
          detail: "node " + stateStr,
          time: lastSeen
        });
      }
    });
    return out;
  }

  function renderAlerts(filter) {
    filter = filter || "all";
    var alerts = buildAlerts().filter(function (a) {
      if (filter !== "all" && a.sev.toLowerCase() !== filter) return false;
      return matchesSearch(a.title + " " + a.detail);
    });
    $("alert-count").textContent = alerts.length + " active alert" + (alerts.length === 1 ? "" : "s");
    var el = $("alerts-list");
    if (alerts.length === 0) {
      el.innerHTML = '<div class="empty"><i>No active alerts — the cluster is calm.</i></div>';
      return;
    }
    el.innerHTML = alerts.map(function (a) {
      return '<div class="alert-row">' +
        '<span class="dot ' + a.cls + '"></span>' +
        '<div style="flex:1;min-width:0;">' +
        '<div style="display:flex;justify-content:space-between;gap:16px;">' +
        '<span class="title" style="color:' + (a.cls === "warn" ? "var(--on-surface)" : "var(--error)") + ';">' + esc(a.title) + '</span>' +
        '<span class="chip ' + (a.active ? "warn" : "neutral") + '">' + (a.active ? "Active" : "Resolved") + '</span>' +
        '</div>' +
        '<div class="detail"><span>' + esc(a.detail) + '</span><span class="t">' + timeAgo(a.time) + '</span></div>' +
        '</div></div>';
    }).join("");
  }

  /* ---------- AI control ---------- */

  function parseIntent(text) {
    var t = String(text || "").trim().toLowerCase();
    var type = null;
    if (t.indexOf("predict") >= 0 || t.indexOf("forecast") >= 0) type = "predict";
    else if (t.indexOf("replace") >= 0 || t.indexOf("prewarm") >= 0 || t.indexOf("blue-green") >= 0) type = "replace";
    else if (t.indexOf("scale") >= 0) type = "scale";
    else if (t.indexOf("migrate") >= 0) type = "migrate";
    else if (t.indexOf("restart") >= 0) type = "restart";
    else if (t.indexOf("kill") >= 0 || t.indexOf("stop") >= 0) type = "stop";
    if (!type) return null;

    var replicas = null;
    var m = /(?:to|=|\s)(\d+)\b/.exec(t);
    if (m) replicas = parseInt(m[1], 10);
    return { type: type, replicas: replicas };
  }

  function extractWorkload(text) {
    var lower = String(text || "").toLowerCase();
    for (var i = 0; i < state.workloads.length; i++) {
      var name = nodeName(state.workloads[i]);
      if (lower.indexOf(name.toLowerCase()) >= 0) return name;
    }
    var known = /(api-gateway|payments-svc|payments|web|auth-worker|auth|worker|ml-inference|observability|billing)/.exec(lower);
    if (known) return known[1];
    var afterVerb = /(?:scale|replace|prewarm|restart|migrate|kill|stop|predict|forecast)\s+([a-z0-9._-]+)/.exec(lower);
    if (afterVerb && afterVerb[1] !== "up" && afterVerb[1] !== "down") return afterVerb[1];
    return state.workloads.length > 0 ? nodeName(state.workloads[0]) : null;
  }

  function setIntentChips(activeType) {
    var chips = {
      scale: $("intent-tag"),
      replace: $("chip-replace"),
      migrate: $("chip-migrate"),
      restart: $("chip-restart")
    };
    Object.keys(chips).forEach(function (k) {
      var el = chips[k];
      if (!el) return;
      el.className = "intent " + (k === activeType ? "on" : "off");
    });
  }

  function clearProposal(label) {
    proposedAction = null;
    $("action-title").textContent = label || "No action proposed";
    $("kv-node").textContent = "—";
    $("kv-conf").textContent = "—";
    $("kv-impact").textContent = "—";
    $("conf-value").textContent = "—";
    $("conf-fill").style.width = "0%";
    setIntentChips(null);
  }

  function buildAction(parsed, wl) {
    var w = state.workloads.filter(function (x) { return nodeName(x) === wl; })[0];
    var spec = w ? nodeSpec(w) : {};
    var wst = w ? nodeStatus(w) : {};
    var node = wst.assigned_node || wst.AssignedNode || (state.nodes[0] ? nodeName(state.nodes[0]) : "local-node");
    var curRepl = spec.replicas || spec.Replicas || 1;
    var nextRepl = parsed.replicas != null ? parsed.replicas : (curRepl + 1);
    var conf = 0.88;
    var impact = "safe dry-run";
    var params = {};
    var title = "";

    if (parsed.type === "scale") {
      conf = 0.88;
      impact = "+" + Math.max(0, nextRepl - curRepl) + " replica(s)";
      params = { replicas: nextRepl, image: spec.image || "nginx:1.25" };
      title = "Scale " + wl + " " + curRepl + " → " + nextRepl + " replicas";
    } else if (parsed.type === "replace") {
      conf = 0.90;
      impact = "zero-downtime blue-green swap";
      params = { image: spec.image || "nginx:1.25", replicas: curRepl };
      title = "Blue-green replace " + wl + " on " + node;
    } else if (parsed.type === "migrate") {
      conf = 0.92;
      impact = "rebalance across nodes";
      title = "Migrate " + wl + " from " + node;
    } else if (parsed.type === "restart") {
      conf = 0.85;
      impact = "rolling restart";
      title = "Restart " + wl + " on " + node;
    } else if (parsed.type === "stop") {
      conf = 0.95;
      impact = "terminates workload";
      title = "Stop " + wl;
    }

    return {
      title: title,
      node: node,
      impact: impact,
      action: {
        type: parsed.type,
        target: "workload:" + wl,
        parameters: params,
        reason: "AI Control console request",
        initiator: "ai-control:gui",
        confidence: conf
      }
    };
  }

  function proposeAction(parsed, wl) {
    if (!parsed || !wl || parsed.type === "predict") {
      clearProposal("No action proposed");
      return null;
    }
    var built = buildAction(parsed, wl);
    proposedAction = built;
    setIntentChips(parsed.type);
    $("action-title").textContent = built.title;
    $("kv-node").textContent = built.node;
    $("kv-conf").textContent = built.action.confidence.toFixed(2);
    $("kv-impact").textContent = built.impact;
    $("conf-value").textContent = built.action.confidence.toFixed(2);
    $("conf-fill").style.width = Math.round(built.action.confidence * 100) + "%";
    return built;
  }

  function appendMsg(role, text, time) {
    var thread = $("ai-thread");
    var div = document.createElement("div");
    div.className = "msg " + role;
    if (role === "user") {
      div.innerHTML = '<div class="bubble">' + esc(text) + '</div><span class="time">just now</span>';
    } else {
      div.innerHTML = '<div class="body">' + text + '</div><span class="time">' + (time || "just now") + '</span>';
    }
    thread.appendChild(div);
    thread.scrollTop = thread.scrollHeight;
  }

  function handleAI(text) {
    if (!text || !text.trim()) return;
    appendMsg("user", text);
    $("ai-input").value = "";

    var lower = text.trim().toLowerCase();
    if (lower === "status" || lower === "help") {
      appendMsg("assistant",
        "Cluster has <b>" + state.nodes.length + "</b> node(s) and <b>" + state.workloads.length + "</b> workload(s). " +
        "Try: <code>scale ml-inference to 4</code>, <code>replace api-gateway</code>, or <code>predict ml-inference</code>.");
      return;
    }

    var parsed = parseIntent(text);
    if (!parsed) {
      appendMsg("assistant", "I can propose <b>scale</b>, <b>replace</b> (blue-green), <b>migrate</b>, <b>restart</b>, or <b>predict</b>. Try: <code>scale ml-inference to 4</code>.");
      clearProposal("No action proposed");
      return;
    }

    var wl = extractWorkload(text);
    if (!wl) {
      appendMsg("assistant", "No workloads found in the cluster yet. Deploy a workload first.");
      clearProposal("No workload selected");
      return;
    }

    if (parsed.type === "predict") {
      fetchJSON("/v1/predict?workload=" + encodeURIComponent(wl))
        .then(function (pred) {
          if (!pred.available) {
            appendMsg("assistant", "Forecast for <b>" + esc(wl) + "</b>: " + esc(pred.reason || "insufficient history"));
            return;
          }
          appendMsg("assistant",
            "Forecast for <b>" + esc(wl) + "</b>: CPU now <b>" + pred.current_cpu_pct.toFixed(1) + "%</b> → 15m <b>" +
            pred.forecast_15m_pct.toFixed(1) + "%</b>, 1h <b>" + pred.forecast_1h_pct.toFixed(1) + "%</b>. " +
            "Recommendation: <b>" + esc(pred.recommendation) + "</b> (" + pred.current_replicas + " → " + pred.recommended_replicas +
            " replicas, confidence <b>" + pred.confidence.toFixed(2) + "</b>).");
          if (pred.recommended_replicas !== pred.current_replicas) {
            proposeAction({ type: "scale", replicas: pred.recommended_replicas }, wl);
          }
        })
        .catch(function (e) {
          appendMsg("assistant", "Predict failed: " + esc(e.message));
        });
      return;
    }

    var built = proposeAction(parsed, wl);
    if (built) {
      appendMsg("assistant",
        "Proposed <b>" + esc(built.title) + "</b> (node <code>" + esc(built.node) + "</code>, confidence <b>" +
        built.action.confidence.toFixed(2) + "</b>). Click <b>Simulate first</b> or <b>Execute</b> on the right.");
    }
  }

  function simulateProposed() {
    if (!proposedAction) {
      appendMsg("assistant", "Describe an action first (e.g. <code>scale ml-inference to 4</code>).");
      return;
    }
    var act = proposedAction.action;
    fetchJSON("/v1/simulate", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ action: act, simulate_only: true })
    }).then(function (sim) {
      if (sim.confidence != null) {
        act.confidence = sim.confidence;
        $("kv-conf").textContent = sim.confidence.toFixed(2);
        $("conf-value").textContent = sim.confidence.toFixed(2);
        $("conf-fill").style.width = Math.round(sim.confidence * 100) + "%";
      }
      appendMsg("assistant",
        "Simulation complete for <b>" + esc(proposedAction.title) + "</b>: recommendation=<b>" + esc(sim.recommendation) +
        "</b>, risk=<b>" + Number(sim.risk_score || 0).toFixed(2) + "</b>, confidence=<b>" + Number(sim.confidence || 0).toFixed(2) + "</b>.");
    }).catch(function (e) {
      appendMsg("assistant", "Simulation failed: " + esc(e.message));
    });
  }

  function executeProposed() {
    if (!proposedAction) {
      appendMsg("assistant", "Describe an action first (e.g. <code>scale ml-inference to 4</code>).");
      return;
    }
    var built = proposedAction;
    fetchJSON("/v1/execute", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(built.action)
    }).then(function (res) {
      appendMsg("assistant",
        "Executed <b>" + esc(built.title) + "</b>: status=<b>" + esc(res.status) + "</b> (" + esc(res.message || "queued") + ").");
      $("action-title").textContent = "Queued: " + built.title;
      refreshState().then(renderOverview);
    }).catch(function (e) {
      appendMsg("assistant", "Execution blocked/failed: <b>" + esc(e.message) + "</b>");
    });
  }

  /* ---------- view routing ---------- */

  function showView(name) {
    activeView = name;
    document.querySelectorAll(".view").forEach(function (v) { v.classList.remove("active"); });
    var view = $("view-" + name);
    if (view) view.classList.add("active");
    document.querySelectorAll(".nav-item").forEach(function (n) {
      n.classList.toggle("active", n.getAttribute("data-view") === name);
    });
    var title = view ? view.getAttribute("data-title") : "ServeEz";
    $("page-title").textContent = title;
    document.title = "ServeEz — " + title;
    if (name === "cost" && !lastCost) runCostCompare();
    if (name === "nodes") renderNodes(getFilter("filter"));
    if (name === "alerts") renderAlerts(getFilter("afilter"));
    if (name === "services") renderServices(getFilter("wfilter"));
  }

  function getFilter(kind) {
    var active = document.querySelector(".filter-chip.active[data-" + kind + "]");
    return active ? active.getAttribute("data-" + kind) : "all";
  }

  /* ---------- wiring ---------- */

  document.querySelectorAll(".nav-item").forEach(function (n) {
    n.addEventListener("click", function () { showView(n.getAttribute("data-view")); });
  });

  document.querySelectorAll("[data-filter]").forEach(function (c) {
    c.addEventListener("click", function () {
      document.querySelectorAll(".filter-chip[data-filter]").forEach(function (x) { x.classList.remove("active"); });
      c.classList.add("active");
      renderNodes(c.getAttribute("data-filter"));
    });
  });
  document.querySelectorAll("[data-wfilter]").forEach(function (c) {
    c.addEventListener("click", function () {
      document.querySelectorAll(".filter-chip[data-wfilter]").forEach(function (x) { x.classList.remove("active"); });
      c.classList.add("active");
      renderServices(c.getAttribute("data-wfilter"));
    });
  });
  document.querySelectorAll("[data-afilter]").forEach(function (c) {
    c.addEventListener("click", function () {
      document.querySelectorAll(".filter-chip[data-afilter]").forEach(function (x) { x.classList.remove("active"); });
      c.classList.add("active");
      renderAlerts(c.getAttribute("data-afilter"));
    });
  });

  $("global-search").addEventListener("input", function (e) {
    searchQuery = String(e.target.value || "").trim().toLowerCase();
    renderNodes(getFilter("filter"));
    renderServices(getFilter("wfilter"));
    renderAlerts(getFilter("afilter"));
  });

  $("refresh-btn").addEventListener("click", function () {
    tick();
  });

  $("cost-compare-btn").addEventListener("click", runCostCompare);
  ["cost-vcpu", "cost-mem", "cost-hours"].forEach(function (id) {
    $(id).addEventListener("keydown", function (e) { if (e.key === "Enter") runCostCompare(); });
  });

  $("ai-send").addEventListener("click", function () { handleAI($("ai-input").value); });
  $("ai-input").addEventListener("keydown", function (e) { if (e.key === "Enter") handleAI($("ai-input").value); });
  $("exec-btn").addEventListener("click", executeProposed);
  $("sim-btn").addEventListener("click", simulateProposed);
  $("deploy-btn").addEventListener("click", function () {
    var name = prompt("Workload name (e.g. web-frontend):");
    if (!name) return;
    var image = prompt("Image (e.g. nginx:1.25):", "nginx:1.25");
    if (!image) return;
    var replStr = prompt("Replicas:", "2");
    var replicas = Math.max(1, parseInt(replStr || "1", 10) || 1);
    fetchJSON("/v1/workloads", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        name: name,
        spec: {
          image: image,
          replicas: replicas,
          type: "service",
          restart_policy: "always",
          strategy: "rolling"
        }
      })
    }).then(function () {
      tick();
    }).catch(function (e) {
      alert("Deploy failed: " + e.message);
    });
  });

  /* ---------- connect node modal ---------- */

  var cnDialog = $("connect-node-dialog");
  var cnStatus = $("cn-status");
  var cnUrlEdited = false;

  function cnCommandText() {
    var nodeID = ($("cn-node-id").value || "").trim();
    var provider = $("cn-provider").value || "aws";
    var runtime = $("cn-runtime").value || "docker";
    var token = ($("cn-token").value || "<join-token>").trim();
    var ctrl = ($("cn-control-url").value || "http://127.0.0.1:8443").trim().replace(/\/+$/, "");
    var params = [
      "token=" + encodeURIComponent(token),
      "provider=" + encodeURIComponent(provider),
      "runtime=" + encodeURIComponent(runtime)
    ];
    if (nodeID) {
      params.push("node_id=" + encodeURIComponent(nodeID));
    }
    return 'curl -fsSL "' + ctrl + '/v1/join.sh?' + params.join("&") + '" | sh';
  }

  function updateCnPreview() {
    $("cn-command-preview").textContent = cnCommandText();
  }

  function setCnStatus(cls, text) {
    if (!text) {
      cnStatus.hidden = true;
      cnStatus.className = "modal-msg";
      cnStatus.textContent = "";
      return;
    }
    cnStatus.hidden = false;
    cnStatus.className = "modal-msg " + cls;
    cnStatus.textContent = text;
  }

  $("connect-node-btn").addEventListener("click", function () {
    setCnStatus("", "");
    updateCnPreview();
    if (typeof cnDialog.showModal === "function") {
      cnDialog.showModal();
    } else {
      cnDialog.setAttribute("open", "");
    }
    $("cn-node-id").focus();
  });

  $("cn-control-url").addEventListener("input", function () { cnUrlEdited = true; });

  ["cn-node-id", "cn-provider", "cn-runtime", "cn-token", "cn-control-url"].forEach(function (id) {
    $(id).addEventListener("input", updateCnPreview);
    $(id).addEventListener("change", updateCnPreview);
  });

  $("cn-close-btn").addEventListener("click", function () { cnDialog.close(); });
  $("cn-cancel-btn").addEventListener("click", function () { cnDialog.close(); });

  $("cn-copy-btn").addEventListener("click", function () {
    var btn = $("cn-copy-btn");
    var txt = cnCommandText();
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(txt).then(function () {
        btn.textContent = "Copied";
        setTimeout(function () { btn.textContent = "Copy"; }, 1500);
      }).catch(function () {});
    }
  });

  $("connect-node-form").addEventListener("submit", function (e) {
    e.preventDefault();
    var nodeID = $("cn-node-id").value.trim();
    var token = $("cn-token").value.trim();
    var provider = $("cn-provider").value;
    var runtime = $("cn-runtime").value;
    var cpuCores = Math.max(1, parseFloat($("cn-cpu").value || "4") || 4);
    var memGB = Math.max(1, parseInt($("cn-mem").value || "16", 10) || 16);
    if (!nodeID || !token) {
      setCnStatus("err", "Node ID and Join Token are required.");
      return;
    }

    var submitBtn = $("cn-submit-btn");
    submitBtn.disabled = true;
    setCnStatus("", "");

    fetchJSON("/v1/nodes/register", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        node_id: nodeID,
        token: token,
        provider: provider,
        runtime: runtime,
        capacity: {
          cpu_cores: cpuCores,
          mem_bytes: memGB * 1024 * 1024 * 1024,
          disk_bytes: 500 * 1024 * 1024 * 1024
        }
      })
    }).then(function () {
      setCnStatus("ok", "Node \"" + nodeID + "\" registered (" + provider + ").");
      tick();
      setTimeout(function () {
        cnDialog.close();
        $("cn-node-id").value = "";
      }, 600);
    }).catch(function (err) {
      setCnStatus("err", "Registration failed: " + err.message);
    }).finally(function () {
      submitBtn.disabled = false;
    });
  });

  /* ---------- boot ---------- */

  function tick() {
    refreshState().then(function () {
      var total = state.nodes.length;
      var bad = 0;
      state.nodes.forEach(function (n) {
        var st = (nodeStatus(n).state || nodeStatus(n).State || "").toLowerCase();
        if (st === "unhealthy" || st === "disconnected" || st === "down") bad++;
      });
      $("foot-status").textContent = total === 0 ? "no agents" :
        (bad === 0 ? total + " nodes · healthy" : total + " nodes · " + bad + " down");
      $("foot-dot").className = "dot " + (bad === 0 ? "ok" : "bad");
      renderOverview();
      renderNodes(getFilter("filter"));
      renderServices(getFilter("wfilter"));
      if (activeView === "alerts") renderAlerts(getFilter("afilter"));
      refreshOverviewCost();
    });
  }

  tick();
  setInterval(tick, POLL_MS);
})();
