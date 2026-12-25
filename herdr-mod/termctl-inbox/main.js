import { View, div } from "gpui-kit";
import { v_flex, h_flex, InputState, Input } from "gpui-base";
import {
  exec,
  watchFolder,
  readTextFile,
  terminals,
  panes,
  focused,
  props,
  layout,
  terminalRows,
  theme,
  home,
  checking,
  notify,
  setBadge,
  setShared,
  nextCommand,
  window as herdrWindow,
  run,
} from "herdr";
import { parseEndpoint, openSSE } from "./sse.js";

function withAlpha(color, alphaHex, fallback) {
  if (typeof color === "string" && color.startsWith("#")) {
    if (color.length === 7) return color + alphaHex;
    if (color.length === 9) return color.slice(0, 7) + alphaHex;
  }
  return fallback;
}

function shortPath(p) {
  if (!p) return "";
  const h = home();
  return p === h ? "~" : p.startsWith(h + "/") ? "~" + p.slice(h.length) : p;
}

function isHttpUrl(p) {
  return typeof p === "string" && /^https?:\/\//i.test(p.trim());
}

function resolveArtifactPath(artifact, project) {
  if (!artifact) return "";
  const a = artifact.trim();
  if (isHttpUrl(a)) return a;
  if (a.startsWith("~/")) return home() + a.slice(1);
  if (a.startsWith("/")) return a;
  if (project) {
    const base = project.replace(/\/+$/, "");
    return `${base}/${a}`;
  }
  return a;
}

function riskColors(risk, t) {
  if (risk === "high") return { bg: t.red || t.blocked || t.accent, fg: t.solid_foreground || t.foreground };
  if (risk === "medium") return { bg: t.yellow || t.working || t.accent, fg: t.background };
  return { bg: t.raised, fg: t.muted };
}

function ttlText(claim) {
  if (!claim || !claim.expires_at) return "";
  const left = Math.round(claim.expires_at - Date.now() / 1000);
  if (left <= 0) return "expired";
  if (left < 60) return `${left}s`;
  return `${Math.round(left / 60)}m`;
}

function readLocalTerminalTail(paneID, maxLines = 24) {
  if (!paneID || !paneID.startsWith("hc:")) return null;
  const addr = paneID.slice(3);
  try {
    const totalRes = terminalRows(addr, 0, 1);
    if (!totalRes || typeof totalRes.total !== "number" || totalRes.total <= 0) return null;
    const count = Math.min(maxLines, totalRes.total);
    const from = Math.max(0, totalRes.total - count);
    const res = terminalRows(addr, from, count);
    if (!res || !Array.isArray(res.rows)) return null;
    return res.rows.map((r) => (r.cells || []).map((c) => c.text || "").join(""));
  } catch (_) {
    return null;
  }
}

export default class TermctlInbox extends View {
  init(_props, cx) {
    this.tab = "command"; // "command" | "board" | "pulse"
    this.boardFilter = "all"; // "all" | "open" | "claimed" | "verify" | "done"
    this.fleetMode = "tree"; // "tree" | "all"
    this.panelWidth = 0;
    this.showOtherPanes = false;
    this.stageMode = false;
    this.stageZoomedPane = null;
    this.stagePane = null;
    this.pulse = null;
    this.pulseLoading = false;

    this.inbox = [];
    this.board = [];
    this.fleet = [];
    this.coordinators = [];
    this.scopes = [];
    this.tasks = [];
    this.channels = { threads: 0, pending_outbox: 0, failed_outbox: 0, last_error: "" };

    this.loading = false;
    this.err = null;
    this.seenPending = new Set();
    this.initialized = false;

    // Server / SSE state
    this.serverInfo = null; // { url, addr, token, pid }
    this.ensuredOnce = false;
    this.sseConnected = false;
    this.sseHandle = null;
    this.streamLoopActive = false;
    this.streamMode = "init"; // "init" | "sse" | "watch"
    this.watchLoopActive = false;
    this.pendingRefresh = false;
    this.debounceActive = false;
    this.pausedByHidden = false;

    // Per-card UI state
    this.dialogCache = {}; // key `${target}:${fp}` -> { loading, data, err }
    this.expandedAsks = new Set();
    this.expandedBoard = new Set();
    this.artifactPreviews = {}; // id -> { loading, text, open }
    this.notePreview = null; // { path, title, loading, text, err }

    this.replyTarget = null;
    this.replyText = "";
    this.replyInput = InputState.new({ value: "" });
    this.replyInput.on("change", (_e, cx) => {
      this.replyText = this.replyInput.value();
      cx.notify();
    });
    this.replyInput.on("submit", (_e, cx) => this.submitReply(cx));

    this.previewPane = null;
    this.previewLines = [];
    this.sendText = "";
    this.sendInput = InputState.new({ value: "" });
    this.sendInput.on("change", (_e, cx) => {
      this.sendText = this.sendInput.value();
      cx.notify();
    });
    this.sendInput.on("submit", (_e, cx) => this.submitPaneSend(cx));

    if (checking()) return;

    this.startCommandLoop(cx);
    this.startStreamLoop(cx);
  }

  isVisible() {
    const w = herdrWindow();
    if (!w) return true;
    return w.visible !== false;
  }

  async runOps(args) {
    const res = await exec("harness-ops", args, { timeout: 8000 });
    const missing = !res || res.code === 127;
    const oldBinary = res && res.code === 2 && /unknown command|unrecognized argument/i.test(res.stderr || "");
    if (!missing && !oldBinary) return res;
    return exec(`${home()}/.local/bin/harness-ops`, args, { timeout: 8000 });
  }

  parseJSON(raw, fallback) {
    try {
      return JSON.parse(raw);
    } catch (_) {
      return fallback;
    }
  }

  parseArray(raw, fallback = []) {
    try {
      const v = JSON.parse(raw);
      if (Array.isArray(v)) return v;
      if (v === null) return [];
    } catch (_) {}
    return Array.isArray(fallback) ? fallback : [];
  }

  stateDir() {
    return `${home()}/.local/state/termctl`;
  }

  async readHealthyServeInfo() {
    try {
      const raw = await readTextFile(`${this.stateDir()}/serve.json`);
      if (raw) {
        const info = this.parseJSON(raw, null);
        if (info && info.url && parseEndpoint(info.url)) {
          try {
            const resp = await fetch(`${info.url}/api/health`);
            if (resp && resp.ok) {
              return info;
            }
          } catch (_) {}
        }
      }
    } catch (_) {}
    return null;
  }

  async ensureServer() {
    // Fast path after initial version check: reuse healthy serve.json without spawning a subprocess.
    if (this.ensuredOnce) {
      const existing = await this.readHealthyServeInfo();
      if (existing) return existing;
    }

    // Ask harness-ops to ensure the singleton loopback server is running on the current binary version.
    let res = await this.runOps(["serve", "ensure", "--json"]);
    if (!res || res.code !== 0) {
      // Fallback for older binary path if PATH binary lacks `serve ensure`.
      if (res && (res.code === 2 || res.code === 127)) {
        res = await exec(`${home()}/.local/bin/harness-ops`, ["serve", "ensure", "--json"], { timeout: 8000 });
      }
    }
    if (res && res.code === 0 && res.stdout) {
      const info = this.parseJSON(res.stdout, null);
      if (info && info.url && parseEndpoint(info.url)) {
        this.ensuredOnce = true;
        return info;
      }
    }
    return this.readHealthyServeInfo();
  }

  authHeaders(extra = {}) {
    const headers = { "X-Termctl-Surface": "herdr", ...extra };
    if (this.serverInfo && this.serverInfo.token) {
      headers.Authorization = `Bearer ${this.serverInfo.token}`;
    }
    return headers;
  }

  trackTelemetry(event, opts = {}) {
    if (!this.serverInfo || !this.serverInfo.url) return;
    const payload = {
      event,
      cmd: opts.cmd || "",
      ok: opts.ok !== false,
      duration_ms: Math.max(0, Math.round(opts.duration_ms || 0)),
      detail: opts.detail || "",
    };
    try {
      fetch(`${this.serverInfo.url}/api/telemetry`, {
        method: "POST",
        headers: this.authHeaders({ "Content-Type": "application/json" }),
        body: JSON.stringify(payload),
      }).catch(() => {});
    } catch (_) {}
  }

  async apiFetch(path, options = {}) {
    if (!this.serverInfo || !this.serverInfo.url) {
      throw new Error("local server not connected");
    }
    const headers = this.authHeaders(options.headers || {});
    if (options.body && !headers["Content-Type"]) {
      headers["Content-Type"] = "application/json";
    }
    const resp = await fetch(`${this.serverInfo.url}${path}`, {
      ...options,
      headers,
    });
    const text = await resp.text();
    let data = null;
    try {
      data = text ? JSON.parse(text) : null;
    } catch (_) {}
    if (!resp.ok) {
      const msg = (data && data.error) || text || `HTTP ${resp.status}`;
      throw new Error(msg);
    }
    return data;
  }

  async close(_cx) {
    if (this.stageMode) {
      this.exitStageLayout();
    }
    this.streamLoopActive = false;
    this.closeSSE();
  }

  findLayoutIds() {
    let sidebarId = null;
    let inboxId = null;
    const hasModDesc = (node, modName) => {
      if (!node || typeof node !== "object") return false;
      if (node.content && node.content.mod === modName) return true;
      if (Array.isArray(node.children)) {
        return node.children.some((ch) => hasModDesc(ch, modName));
      }
      return false;
    };
    const walk = (node) => {
      if (!node || typeof node !== "object") return;
      if (!sidebarId && (node.id === "sidebar" || (node.id && node.type !== "block" && hasModDesc(node, "sheet-side") && node.id !== "root" && node.id !== "work"))) {
        sidebarId = node.id;
      }
      if (!inboxId && node.id && node.content && node.content.mod === "termctl-inbox") {
        inboxId = node.id;
      }
      if (Array.isArray(node.children)) {
        for (const ch of node.children) walk(ch);
      }
    };
    try {
      walk(layout());
    } catch (_) {}
    return { sidebarId, inboxId };
  }

  exitStageLayout() {
    const { sidebarId, inboxId } = this.findLayoutIds();
    if (this.stageZoomedPane) {
      try {
        const cur = panes().find((x) => x.pane === this.stageZoomedPane);
        if (cur && cur.zoomed) {
          run("pane.zoom", { pane: this.stageZoomedPane });
        }
      } catch (_) {}
      this.stageZoomedPane = null;
    }
    if (sidebarId) run("layout.show", { id: sidebarId });
    if (inboxId) run("layout.resize", { id: inboxId, px: 360 });
    this.stageMode = false;
    this.stagePane = null;
  }

  leadCoordinator() {
    return this.coordinators.find((c) => c && c.lead) || null;
  }

  primaryCoordinator() {
    return this.leadCoordinator() || this.coordinators[0] || null;
  }

  coordDisplayName(c) {
    if (!c) return "";
    if (c.name) return c.name;
    if (c.project) {
      const base = shortPath(c.project).replace(/\/+$/, "").split("/").pop();
      if (base && base !== "~") return base;
    }
    return c.pane || "";
  }

  focusedPaneContext() {
    const foc = (() => {
      try {
        return focused();
      } catch (_) {
        return null;
      }
    })();
    const focusedHc = foc && foc.terminal ? `hc:${foc.terminal}` : "";
    const focusedPaneInfo = (() => {
      if (!foc || !foc.terminal) return null;
      try {
        return panes().find((x) => x.terminal === foc.terminal) || null;
      } catch (_) {
        return null;
      }
    })();
    return { foc, focusedHc, focusedPaneInfo };
  }

  toggleStageMode(cx, coordPane) {
    const { sidebarId, inboxId } = this.findLayoutIds();
    const switchTarget = this.stageMode && coordPane && this.stagePane && coordPane !== this.stagePane;
    if (!this.stageMode || switchTarget) {
      if (switchTarget && this.stageZoomedPane) {
        try {
          const prev = panes().find((x) => x.pane === this.stageZoomedPane);
          if (prev && prev.zoomed) run("pane.zoom", { pane: this.stageZoomedPane });
        } catch (_) {}
        this.stageZoomedPane = null;
      }
      if (coordPane) {
        this.focusPaneTarget(coordPane);
        try {
          const addr = coordPane.startsWith("hc:") ? coordPane.slice(3) : "";
          const allP = panes();
          const p = addr ? allP.find((x) => x.terminal === addr) : null;
          if (p && !p.zoomed && allP.filter((o) => o.tab === p.tab).length > 1) {
            run("pane.zoom", { pane: p.pane });
            this.stageZoomedPane = p.pane;
          }
        } catch (_) {}
      }
      if (!this.stageMode) {
        if (sidebarId) run("layout.hide", { id: sidebarId });
        if (inboxId) run("layout.resize", { id: inboxId, px: 340 });
      }
      this.stageMode = true;
      this.stagePane = coordPane || null;
      this.trackTelemetry("herdr.tab", { ok: true, detail: "stage:on" });
    } else {
      this.exitStageLayout();
      this.trackTelemetry("herdr.tab", { ok: true, detail: "stage:off" });
    }
    this.publishSharedState();
    if (cx && cx.notify) cx.notify();
  }

  isMissionMode() {
    return props()?.mode === "mission" || this.panelWidth >= 700;
  }

  isRailMode() {
    return props()?.mode !== "mission" && this.panelWidth > 0 && this.panelWidth < 120;
  }

  openMissionTab() {
    this.trackTelemetry("herdr.tab", { ok: true, detail: "mission" });
    run("tab.new", { name: "Mission Control", mod: "termctl-inbox", props: { mode: "mission" } });
  }

  startCommandLoop(cx) {
    cx.spawn(async (cx) => {
      for (;;) {
        let cmd = "";
        try {
          cmd = await nextCommand();
        } catch (_) {
          break;
        }
        if (cmd === "refresh") {
          await this.refreshSnapshot(cx, this.tab === "command" || this.isMissionMode());
          if (this.tab === "pulse" || this.isMissionMode()) {
            await this.refreshPulse(cx);
          }
        } else if (cmd === "reconnect") {
          this.closeSSE();
          this.serverInfo = null;
          this.startStreamLoop(cx);
        } else if (cmd === "tab-inbox" || cmd === "tab-fleet" || cmd === "tab-command") {
          this.tab = "command";
          await this.refreshSnapshot(cx, true);
        } else if (cmd === "tab-board") {
          this.tab = "board";
        } else if (cmd === "tab-pulse") {
          this.tab = "pulse";
          await this.refreshPulse(cx);
        } else if (cmd === "open-mission") {
          this.openMissionTab();
        } else if (cmd === "toggle-stage") {
          const { focusedHc } = this.focusedPaneContext();
          const focusedCoord = focusedHc ? this.coordinators.find((c) => c && c.pane === focusedHc) : null;
          const primary = (focusedCoord && focusedCoord.pane) || (this.primaryCoordinator() && this.primaryCoordinator().pane) || "";
          this.toggleStageMode(cx, primary);
        } else if (cmd === "jump-coord") {
          const primary = (this.primaryCoordinator() && this.primaryCoordinator().pane) || "";
          if (primary) this.focusPaneTarget(primary);
        } else if (cmd === "next-pending") {
          const pending = this.inbox.filter((x) => x.status === "pending");
          if (pending.length > 0) {
            this.tab = "command";
            const first = pending[0];
            if (first.pane && first.pane.startsWith("hc:")) {
              this.focusPaneTarget(first.pane);
            }
          }
        } else if (cmd === "focus") {
          // Focusable mod marker; keep view ready.
        }
        cx.notify();
      }
    });
  }

  closeSSE() {
    if (this.sseHandle) {
      this.sseHandle.close();
      this.sseHandle = null;
    }
    this.sseConnected = false;
  }

  startStreamLoop(cx) {
    if (this.streamLoopActive) return;
    this.streamLoopActive = true;
    this.pausedByHidden = false;

    cx.spawn(async (cx) => {
      let backoffMs = 1000;
      try {
        while (this.streamLoopActive) {
          const info = await this.ensureServer();
          if (!info) {
            this.serverInfo = null;
            this.sseConnected = false;
            this.streamMode = "watch";
            this.publishSharedState();
            cx.notify();
            if (!this.isVisible()) {
              this.pausedByHidden = true;
              break;
            }
            this.startWatchFallback(cx);
            this.trackTelemetry("herdr.sse_fallback", { ok: true, detail: "watch" });
            await cx.sleep(Math.min(backoffMs, 10000));
            backoffMs = Math.min(backoffMs === 1000 ? 2000 : backoffMs === 2000 ? 5000 : 10000, 10000);
            continue;
          }

          this.serverInfo = info;
          this.streamMode = "sse";
          const ep = parseEndpoint(info.url);
          if (!ep) {
            await cx.sleep(3000);
            continue;
          }

          let streamErrored = false;
          const handle = openSSE({
            host: ep.host,
            port: ep.port,
            path: `${ep.pathPrefix}/api/events`,
            token: info.token || "",
            onOpen: () => {
              this.sseConnected = true;
              this.err = null;
              backoffMs = 1000;
              this.publishSharedState();
              this.scheduleRefresh(cx, 10);
              this.trackTelemetry("herdr.sse_connect", { ok: true });
              cx.notify();
            },
            onEvent: (eventName) => {
              if (eventName === "ready" || eventName === "change") {
                this.scheduleRefresh(cx, eventName === "ready" ? 10 : 150);
              }
            },
            onError: () => {
              streamErrored = true;
              this.sseConnected = false;
              this.publishSharedState();
              cx.notify();
            },
          });
          this.sseHandle = handle;
          await handle.done;
          this.sseConnected = false;
          this.sseHandle = null;
          this.publishSharedState();
          this.trackTelemetry("herdr.sse_disconnect", { ok: !streamErrored });
          cx.notify();

          if (!this.isVisible()) {
            this.pausedByHidden = true;
            break;
          }
          await cx.sleep(streamErrored ? backoffMs : 1000);
          if (streamErrored) {
            backoffMs = backoffMs === 1000 ? 2000 : backoffMs === 2000 ? 5000 : 10000;
          }
        }
      } finally {
        this.streamLoopActive = false;
      }
    });
  }

  startWatchFallback(cx) {
    if (this.watchLoopActive) return;
    this.watchLoopActive = true;
    cx.spawn(async (cx) => {
      try {
        while (this.streamMode === "watch") {
          if (!this.isVisible()) {
            this.pausedByHidden = true;
            break;
          }
          await this.refreshViaCLI(cx);
          await watchFolder(this.stateDir());
          await cx.sleep(250);
        }
      } catch (_) {
      } finally {
        this.watchLoopActive = false;
      }
    });
  }

  scheduleRefresh(cx, delayMs = 150) {
    this.pendingRefresh = true;
    if (this.debounceActive) return;
    this.debounceActive = true;
    cx.spawn(async (cx) => {
      try {
        while (this.pendingRefresh) {
          this.pendingRefresh = false;
          await cx.sleep(delayMs);
          await this.refreshSnapshot(cx, (this.tab === "command" || this.isMissionMode()) && this.isVisible());
          if ((this.tab === "pulse" || this.isMissionMode()) && this.isVisible()) {
            await this.refreshPulse(cx);
          }
        }
      } finally {
        this.debounceActive = false;
      }
    });
  }

  async refreshSnapshot(cx, includeFleet = false) {
    if (this.loading) return;
    this.loading = true;
    cx.notify();
    try {
      if (this.serverInfo && this.serverInfo.url) {
        const snap = await this.apiFetch(`/api/snapshot?fleet=${includeFleet ? "1" : "0"}`);
        this.applySnapshot(snap, cx);
        this.err = null;
      } else {
        await this.refreshViaCLI(cx);
      }
    } catch (e) {
      this.err = String(e && e.message ? e.message : e);
      // Fallback to CLI once if server dropped mid-request.
      if (this.serverInfo && !this.sseConnected) {
        await this.refreshViaCLI(cx);
      }
    } finally {
      this.loading = false;
      cx.notify();
    }
  }

  async refreshPulse(cx) {
    if (this.pulseLoading || !this.serverInfo || !this.serverInfo.url) return;
    this.pulseLoading = true;
    try {
      const sum = await this.apiFetch("/api/telemetry/summary?days=7&limit=10");
      if (sum && typeof sum === "object") {
        this.pulse = sum;
      }
    } catch (_) {
      // Keep last good pulse summary quietly when endpoint is unavailable.
    } finally {
      this.pulseLoading = false;
      if (cx && cx.notify) cx.notify();
    }
  }

  async refreshViaCLI(cx) {
    const calls = [
      this.runOps(["inbox", "ls", "--json"]),
      this.runOps(["board", "ls", "--json"]),
      this.runOps(["coordinator", "status", "--all", "--json"]),
    ];
    if (this.tab === "command" || this.isMissionMode()) {
      calls.push(this.runOps(["ls", "--all", "--json"]));
    }
    const results = await Promise.all(calls);
    const [inRes, bdRes, coRes, flRes] = results;
    if (inRes && inRes.code === 0 && inRes.stdout) this.inbox = this.parseArray(inRes.stdout, this.inbox);
    if (bdRes && bdRes.code === 0 && bdRes.stdout) this.board = this.parseArray(bdRes.stdout, this.board);
    if (coRes && coRes.code === 0 && coRes.stdout) this.coordinators = this.parseArray(coRes.stdout, this.coordinators);
    if (flRes && flRes.code === 0 && flRes.stdout) this.fleet = this.parseArray(flRes.stdout, this.fleet);
    const failed = results.find((r) => r && r.code !== 0);
    this.err = failed ? (failed.stderr || "harness-ops error") : null;
    this.afterDataUpdated(cx);
  }

  applySnapshot(snap, cx) {
    if (!snap || typeof snap !== "object") return;
    if ("inbox" in snap) this.inbox = Array.isArray(snap.inbox) ? snap.inbox : [];
    if ("board" in snap) this.board = Array.isArray(snap.board) ? snap.board : [];
    if (snap.fleet_included) this.fleet = Array.isArray(snap.fleet) ? snap.fleet : [];
    this.coordinators = Array.isArray(snap.coordinators) ? snap.coordinators : [];
    this.scopes = Array.isArray(snap.scopes) ? snap.scopes : [];
    this.tasks = Array.isArray(snap.tasks) ? snap.tasks : [];
    if (this.stageMode && this.coordinators.length === 0) {
      this.exitStageLayout();
    }
    if (snap.channels && typeof snap.channels === "object") this.channels = snap.channels;
    this.afterDataUpdated(cx);
  }

  afterDataUpdated(cx) {
    const pending = this.inbox.filter((x) => x.status === "pending");
    setBadge(pending.length > 0 ? String(pending.length) : null);
    this.publishSharedState();

    // Prune resolved dialog cache entries so recurring fingerprints re-inspect cleanly.
    const activeDlgKeys = new Set();
    for (const item of pending) {
      if (item.source === "dialog" && item.dialog && item.dialog.target && item.dialog.fingerprint) {
        activeDlgKeys.add(`${item.dialog.target}:${item.dialog.fingerprint}`);
      }
    }
    for (const k of Object.keys(this.dialogCache)) {
      if (!activeDlgKeys.has(k)) delete this.dialogCache[k];
    }

    // Auto-inspect any pending dialog cards not yet cached for this fingerprint.
    if (this.serverInfo && this.serverInfo.url) {
      for (const item of pending) {
        if (item.source === "dialog" && item.dialog && item.dialog.target && item.dialog.fingerprint) {
          const key = `${item.dialog.target}:${item.dialog.fingerprint}`;
          if (!this.dialogCache[key]) {
            this.inspectDialog(cx, item.dialog.target, item.dialog.fingerprint);
          }
        }
      }
    }

    if (this.initialized) {
      for (const item of pending) {
        if (!this.seenPending.has(item.id)) {
          const isHc = item.pane && item.pane.startsWith("hc:");
          notify({
            title: item.source === "dialog" ? `Dialog: ${item.title}` : `Inbox: ${item.title}`,
            body: item.summary || `${item.risk} · ${item.backend || "agent"}`,
            level: item.risk === "high" || item.source === "dialog" ? "warning" : "info",
            timeout: 6000,
            action: isHc && item.source === "dialog"
              ? { name: "agent.focus", args: { terminal: item.pane.slice(3) } }
              : { name: "mod.open", args: { name: "termctl-inbox" } },
          });
        }
      }
    }
    this.seenPending = new Set(pending.map((x) => x.id));
    this.initialized = true;
  }

  publishSharedState() {
    const pendingByPane = {};
    for (const item of this.inbox) {
      if (item.status === "pending" && item.pane) {
        pendingByPane[item.pane] = (pendingByPane[item.pane] || 0) + 1;
      }
    }
    const coordinatorsByPane = {};
    for (const c of this.coordinators) {
      if (c && c.pane) {
        coordinatorsByPane[c.pane] = {
          pane: c.pane,
          name: c.name || "",
          lead: Boolean(c.lead),
          parent: c.parent || "",
          project: c.project || "",
        };
      }
    }
    const scopesByPane = {};
    const scopeByPane = {};
    for (const s of this.scopes) {
      if (s && s.pane) {
        const entry = { name: s.name, badge: s.badge || "", sub_depth: s.sub_depth || 0, state: s.state || "", owner: s.owner || "" };
        scopesByPane[s.pane] = entry;
        scopeByPane[s.pane] = entry;
      }
    }
    const taskByPane = {};
    let activeTasksCount = 0;
    let blockedCount = 0;
    for (const tk of this.tasks) {
      if (!tk) continue;
      if (tk.status === "running" || tk.status === "waiting" || tk.status === "blocked") {
        activeTasksCount++;
      }
      if (tk.has_dialog || tk.status === "blocked") {
        blockedCount++;
      }
      if (tk.pane) {
        taskByPane[tk.pane] = { id: tk.id, title: tk.title || "", status: tk.status || "", owner: tk.owner || "" };
      }
    }
    const totalPending = this.inbox.filter((x) => x.status === "pending").length;
    for (const s of this.scopes) {
      if (s && s.has_dialog && !s.pane) blockedCount++;
    }
    const leadCoord = this.leadCoordinator();
    const primaryCoord = this.primaryCoordinator();
    const leadCoordinator = leadCoord && leadCoord.pane ? leadCoord.pane : "";
    const primaryCoordinator = primaryCoord && primaryCoord.pane ? primaryCoord.pane : "";
    setShared("termctl.state", {
      connected: this.sseConnected,
      url: this.serverInfo ? this.serverInfo.url : "",
      pendingCount: totalPending,
      totalPending,
      activeTasksCount,
      blockedCount,
      leadCoordinator,
      primaryCoordinator,
      stageMode: Boolean(this.stageMode),
      pendingByPane,
      coordinatorsByPane,
      scopesByPane,
      scopeByPane,
      taskByPane,
    });
  }

  inspectDialog(cx, target, fp) {
    const key = `${target}:${fp}`;
    this.dialogCache[key] = { loading: true, data: null, err: null };
    cx.spawn(async (cx) => {
      try {
        const data = await this.apiFetch(`/api/dialogs/${encodeURIComponent(target)}/inspect`);
        this.dialogCache[key] = { loading: false, data, err: null };
        if (!data || !data.dialog) {
          this.scheduleRefresh(cx, 40);
        }
      } catch (e) {
        this.dialogCache[key] = { loading: false, data: null, err: String(e.message || e) };
      }
      cx.notify();
    });
  }

  toggleArtifactPreview(cx, item) {
    const id = item.id;
    const cur = this.artifactPreviews[id];
    if (cur && cur.open) {
      this.artifactPreviews[id] = { ...cur, open: false };
      cx.notify();
      return;
    }
    this.artifactPreviews[id] = { loading: true, text: "", open: true };
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        if (this.serverInfo && this.serverInfo.url) {
          const data = await this.apiFetch(`/api/inbox/${encodeURIComponent(id)}`);
          const text = (data && data.artifact_preview) || "(No inline text preview available)";
          this.artifactPreviews[id] = { loading: false, text, open: true };
        } else {
          const full = resolveArtifactPath(item.ask?.artifact, item.project);
          const raw = isHttpUrl(full) ? null : await readTextFile(full);
          this.artifactPreviews[id] = { loading: false, text: raw || "(Preview unavailable offline)", open: true };
        }
      } catch (e) {
        this.artifactPreviews[id] = { loading: false, text: `Error: ${e.message || e}`, open: true };
      }
      cx.notify();
    });
  }

  openNotePreview(cx, path, title) {
    if (!path) return;
    if (this.notePreview && this.notePreview.path === path) {
      this.notePreview = null;
      cx.notify();
      return;
    }
    this.notePreview = { path, title, loading: true, text: "", err: null };
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        if (this.serverInfo && this.serverInfo.url) {
          const data = await this.apiFetch(`/api/notes/read?path=${encodeURIComponent(path)}`);
          this.notePreview = { path, title, loading: false, text: (data && data.content) || "(empty)", err: null };
        } else {
          const expanded = path.startsWith("~/") ? home() + path.slice(1) : path;
          const raw = await readTextFile(expanded);
          this.notePreview = { path, title, loading: false, text: raw || "(not found)", err: null };
        }
      } catch (e) {
        this.notePreview = { path, title, loading: false, text: "", err: String(e.message || e) };
      }
      cx.notify();
    });
  }

  act(cx, { apiPath, method = "POST", body = null, cliFallback = null }) {
    cx.spawn(async (cx) => {
      try {
        if (this.serverInfo && this.serverInfo.url && apiPath) {
          await this.apiFetch(apiPath, {
            method,
            body: body ? JSON.stringify(body) : undefined,
          });
          this.err = null;
        } else if (cliFallback) {
          const res = await this.runOps(cliFallback);
          if (res.code !== 0) {
            this.err = res.stderr || res.stdout || `exit ${res.code}`;
          } else {
            this.err = null;
          }
        }
      } catch (e) {
        this.err = String(e && e.message ? e.message : e);
        this.trackTelemetry("herdr.action_error", { cmd: apiPath || (cliFallback && cliFallback[0]) || "act", ok: false });
      }
      await this.refreshSnapshot(cx, this.tab === "command" || this.isMissionMode());
    });
  }

  submitReply(cx) {
    const id = this.replyTarget;
    const text = (this.replyText || "").trim();
    if (!id || !text) return;
    this.replyTarget = null;
    this.replyText = "";
    this.replyInput.set_value("");
    this.act(cx, {
      apiPath: `/api/inbox/${encodeURIComponent(id)}/reply`,
      body: { text },
      cliFallback: ["inbox", "reply", id, "--text", text, "--by", "herdr"],
    });
  }

  focusPaneTarget(paneID) {
    if (!paneID) return;
    if (paneID.startsWith("hc:")) {
      const addr = paneID.slice(3);
      try {
        if (panes().some((p) => p.terminal === addr)) {
          run("pane.focus", { terminal: addr });
          return;
        }
      } catch (_) {}
      run("agent.focus", { terminal: addr });
    }
  }

  peekPaneTarget(paneID) {
    if (!paneID || !paneID.startsWith("hc:")) return;
    run("terminal.peek", { terminal: paneID.slice(3) });
  }

  openPanePreview(cx, paneInfo) {
    this.previewPane = paneInfo;
    const localTail = readLocalTerminalTail(paneInfo.id, 24);
    if (localTail) {
      this.previewLines = localTail;
      cx.notify();
      return;
    }
    this.previewLines = ["Loading..."];
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        if (this.serverInfo && this.serverInfo.url && paneInfo.id.includes(":")) {
          const sep = paneInfo.id.indexOf(":");
          const backend = paneInfo.id.slice(0, sep);
          const id = paneInfo.id.slice(sep + 1);
          const data = await this.apiFetch(`/api/panes/${encodeURIComponent(backend)}/${encodeURIComponent(id)}/read?lines=24`);
          this.previewLines = (data && Array.isArray(data.lines) ? data.lines : []).slice(-24);
        } else {
          const res = await this.runOps(["read", paneInfo.id, "-n", "25"]);
          this.previewLines = res.code === 0 ? (res.stdout || "").split("\n").slice(-24) : [res.stderr || `exit ${res.code}`];
        }
      } catch (e) {
        this.previewLines = [String(e.message || e)];
      }
      cx.notify();
    });
  }

  submitPaneSend(cx) {
    const fp = this.previewPane;
    const text = (this.sendText || "").trim();
    if (!fp || !text) return;
    this.sendText = "";
    this.sendInput.set_value("");
    cx.spawn(async (cx) => {
      try {
        if (this.serverInfo && this.serverInfo.url && fp.id.includes(":")) {
          const sep = fp.id.indexOf(":");
          const backend = fp.id.slice(0, sep);
          const id = fp.id.slice(sep + 1);
          await this.apiFetch(`/api/panes/${encodeURIComponent(backend)}/${encodeURIComponent(id)}/send`, {
            method: "POST",
            body: JSON.stringify({ text }),
          });
        } else {
          const res = await this.runOps(["inbox", "send", fp.id, text]);
          if (res.code !== 0) throw new Error(res.stderr || `exit ${res.code}`);
        }
        this.err = null;
        this.openPanePreview(cx, fp);
      } catch (e) {
        this.err = String(e.message || e);
      }
      cx.notify();
    });
  }

  interruptPane(cx, paneID) {
    if (!paneID || !paneID.includes(":")) return;
    const sep = paneID.indexOf(":");
    const backend = paneID.slice(0, sep);
    const id = paneID.slice(sep + 1);
    this.act(cx, {
      apiPath: `/api/panes/${encodeURIComponent(backend)}/${encodeURIComponent(id)}/interrupt`,
      cliFallback: ["interrupt", paneID],
    });
  }

  btn(t, id, label, primary, onClick, disabled = false) {
    return h_flex()
      .id(id)
      .h(24)
      .px(8)
      .items_center()
      .rounded(5)
      .border_1()
      .border_color(disabled ? t.border : primary ? (t.solid || t.accent) : t.input)
      .bg(disabled ? t.background : primary ? (t.solid || t.accent) : t.raised)
      .text_color(disabled ? t.dim : primary ? (t.solid_foreground || t.foreground) : t.foreground)
      .text_size(11)
      .font_medium()
      .when(!disabled, (el) => el.cursor_pointer().hover((s) => s.opacity(0.86)))
      .on_click((e, cx) => {
        e.stop_propagation?.();
        if (!disabled) onClick(cx);
      })
      .child(label);
  }

  renderTabs(t, cx) {
    const pendingCount = this.inbox.filter((x) => x.status === "pending").length;
    const tabs = [
      { id: "command", label: pendingCount > 0 ? `Command (${pendingCount})` : "Command" },
      { id: "board", label: `Board (${this.board.length})` },
      { id: "pulse", label: "Pulse" },
    ];
    return h_flex()
      .gap(4)
      .items_center()
      .children(
        tabs.map((tab) => {
          const active = this.tab === tab.id;
          return h_flex()
            .id(`tab-${tab.id}`)
            .h(26)
            .px(9)
            .items_center()
            .rounded(6)
            .when(active, (el) => el.bg(t.raised).border_1().border_color(t.accent))
            .text_color(active ? t.foreground : t.dim)
            .text_size(11.5)
            .font_medium()
            .cursor_pointer()
            .on_click((_e, cx) => {
              if (this.tab !== tab.id) {
                this.trackTelemetry("herdr.tab", { ok: true, detail: `tab:${tab.id}` });
              }
              this.tab = tab.id;
              if (tab.id === "command") {
                this.refreshSnapshot(cx, true);
              } else if (tab.id === "pulse") {
                this.refreshPulse(cx);
                cx.notify();
              } else {
                cx.notify();
              }
            })
            .child(tab.label);
        })
      );
  }

  renderChannelBanner(t) {
    const ch = this.channels || {};
    if (!ch.failed_outbox && !ch.pending_outbox) return null;
    const hasFail = ch.failed_outbox > 0;
    const msg = hasFail
      ? `Bridge: ${ch.failed_outbox} failed · ${ch.pending_outbox} queued${ch.last_error ? ` (${ch.last_error})` : ""}`
      : `Bridge: ${ch.pending_outbox} outbound queued`;
    return div()
      .px(8)
      .py(5)
      .rounded(6)
      .bg(t.raised)
      .border_1()
      .border_color(hasFail ? (t.red || t.blocked || t.accent) : t.input)
      .text_size(10.5)
      .text_color(hasFail ? (t.red || t.blocked || t.accent) : t.muted)
      .child(msg);
  }

  renderInbox(t, cx) {
    if (this.inbox.length === 0) {
      return div().p(16).text_size(12.5).text_color(t.dim).child("Inbox clear. No pending asks or dialogs.");
    }
    return v_flex().gap(10).children(
      this.inbox.map((it) => {
        const rc = riskColors(it.risk, t);
        const isDlg = it.source === "dialog" && it.dialog;
        const ask = it.ask;
        const isHc = it.pane && it.pane.startsWith("hc:");
        const card = v_flex()
          .id(`card-${it.id}`)
          .p(10)
          .gap(6)
          .rounded(8)
          .bg(t.raised)
          .border_1()
          .border_color(isDlg ? (t.red || t.blocked || t.accent) : t.input)
          .child(
            h_flex()
              .gap(6)
              .items_center()
              .child(
                div()
                  .px(6)
                  .py(1)
                  .rounded(4)
                  .bg(rc.bg)
                  .text_color(rc.fg)
                  .text_size(10)
                  .font_semibold()
                  .child(isDlg ? "DIALOG" : (it.risk || "med").toUpperCase())
              )
              .child(div().flex_1().text_size(12.5).font_semibold().text_color(t.foreground).child(it.title))
          )
          .child(
            h_flex()
              .gap(6)
              .items_center()
              .child(
                div()
                  .flex_1()
                  .truncate()
                  .text_size(10.5)
                  .text_color(t.dim)
                  .child([it.backend, it.harness, shortPath(it.project)].filter(Boolean).join(" · "))
              )
              .when(isHc, (el) =>
                el
                  .child(this.btn(t, `foc-${it.id}`, "Focus", false, () => this.focusPaneTarget(it.pane)))
                  .child(this.btn(t, `pek-${it.id}`, "Peek", false, () => this.peekPaneTarget(it.pane)))
              )
          );

        if (it.summary) {
          card.child(div().text_size(11.5).text_color(t.muted).child(it.summary));
        }

        if (isDlg) {
          const cacheKey = `${it.dialog.target}:${it.dialog.fingerprint}`;
          const inspected = this.dialogCache[cacheKey];
          const dlg = inspected && inspected.data && inspected.data.dialog;
          const tailLines =
            (inspected && inspected.data && Array.isArray(inspected.data.lines) && inspected.data.lines) ||
            readLocalTerminalTail(it.pane, 10) ||
            [];

          if (dlg && dlg.body) {
            card.child(
              div()
                .p(7)
                .rounded(5)
                .bg(t.background)
                .text_size(10.5)
                .text_color(t.muted)
                .child(dlg.body)
            );
          } else if (tailLines.length > 0) {
            card.child(
              v_flex()
                .p(7)
                .gap(1)
                .rounded(5)
                .bg(t.background)
                .children(tailLines.slice(-8).map((ln) => div().text_size(10).text_color(t.dim).child(ln || " ")))
            );
          } else if (inspected && inspected.loading) {
            card.child(div().text_size(10.5).text_color(t.dim).child("Inspecting live dialog..."));
          }

          const unsafe = dlg && (dlg.ambiguous || dlg.hidden || dlg.truncated);
          if (unsafe) {
            const flags = [dlg.ambiguous && "ambiguous", dlg.hidden && "hidden lines", dlg.truncated && "truncated"].filter(Boolean).join(", ");
            card.child(
              div()
                .px(7)
                .py(4)
                .rounded(5)
                .bg(t.background)
                .text_size(10.5)
                .text_color(t.red || t.blocked || t.accent)
                .child(`Cannot auto-answer (${flags}). Inspect pane or Deny.`)
            );
          }

          if (dlg && Array.isArray(dlg.options) && dlg.options.length > 0) {
            card.child(
              v_flex().pt(2).gap(4).children(
                dlg.options.map((opt) => {
                  const label = `${opt.n}. ${opt.text}${opt.persist ? " [persist]" : ""}`;
                  const isFirstSafe = opt.n === 1 && !opt.persist && !unsafe;
                  return this.btn(
                    t,
                    `dlg-${it.id}-${opt.n}`,
                    label,
                    isFirstSafe,
                    (cx) =>
                      this.act(cx, {
                        apiPath: `/api/dialogs/${encodeURIComponent(it.dialog.target)}/answer`,
                        body: { choice: opt.n, expect: it.dialog.fingerprint, persist: Boolean(opt.persist) },
                        cliFallback: [
                          "inbox",
                          "answer",
                          it.dialog.target,
                          String(opt.n),
                          "--expect",
                          it.dialog.fingerprint,
                          ...(opt.persist ? ["--persist"] : []),
                        ],
                      }),
                    Boolean(unsafe)
                  );
                })
              )
            );
          }

          card.child(
            h_flex()
              .pt(3)
              .gap(6)
              .child(
                this.btn(t, `dlg-x-${it.id}`, "Deny (Esc)", false, (cx) =>
                  this.act(cx, {
                    apiPath: `/api/dialogs/${encodeURIComponent(it.dialog.target)}/deny`,
                    body: { expect: it.dialog.fingerprint },
                    cliFallback: ["inbox", "deny", it.dialog.target, "--expect", it.dialog.fingerprint],
                  })
                )
              )
              .child(
                this.btn(t, `dlg-re-${it.id}`, "Re-read", false, (cx) =>
                  this.inspectDialog(cx, it.dialog.target, it.dialog.fingerprint)
                )
              )
          );
        } else if (ask) {
          if (ask.body) {
            const expanded = this.expandedAsks.has(it.id);
            card.child(
              v_flex()
                .gap(4)
                .child(
                  h_flex().child(
                    this.btn(t, `body-${it.id}`, expanded ? "Hide Details" : "Details", false, (cx) => {
                      if (expanded) this.expandedAsks.delete(it.id);
                      else this.expandedAsks.add(it.id);
                      cx.notify();
                    })
                  )
                )
                .when(expanded, (el) =>
                  el.child(
                    div()
                      .p(8)
                      .rounded(5)
                      .bg(t.background)
                      .text_size(11)
                      .text_color(t.muted)
                      .child(ask.body)
                  )
                )
            );
          }

          if (ask.artifact) {
            const resolved = resolveArtifactPath(ask.artifact, it.project);
            const ap = this.artifactPreviews[it.id];
            card.child(
              v_flex()
                .gap(4)
                .child(
                  h_flex()
                    .pt(2)
                    .gap(6)
                    .items_center()
                    .child(div().flex_1().truncate().text_size(10.5).text_color(t.accent).child(shortPath(ask.artifact)))
                    .child(this.btn(t, `art-pre-${it.id}`, ap && ap.open ? "Hide" : "Preview", false, (cx) => this.toggleArtifactPreview(cx, it)))
                    .child(
                      this.btn(t, `art-op-${it.id}`, "Open", false, (_cx) => {
                        if (isHttpUrl(resolved)) {
                          _cx.open_url(resolved);
                        } else {
                          exec("open", [resolved]);
                        }
                      })
                    )
                )
                .when(Boolean(ap && ap.open), (el) =>
                  el.child(
                    div()
                      .p(7)
                      .rounded(5)
                      .bg(t.background)
                      .text_size(10.5)
                      .text_color(t.muted)
                      .child(ap.loading ? "Loading preview..." : (ap.text || "(empty)").slice(0, 1800))
                  )
                )
            );
          }

          if (ask.options && ask.options.length > 0) {
            card.child(
              v_flex().pt(3).gap(5).children(
                ask.options.map((opt) =>
                  v_flex()
                    .id(`opt-wrap-${it.id}-${opt.key}`)
                    .gap(2)
                    .child(
                      this.btn(
                        t,
                        `opt-${it.id}-${opt.key}`,
                        `${opt.key}. ${opt.label}${opt.recommended ? " *" : ""}`,
                        Boolean(opt.recommended),
                        (cx) =>
                          this.act(cx, {
                            apiPath: `/api/inbox/${encodeURIComponent(it.id)}/reply`,
                            body: { pick: opt.key },
                            cliFallback: ["inbox", "reply", it.id, "--pick", opt.key, "--by", "herdr"],
                          })
                      )
                    )
                    .when(Boolean(opt.description), (el) =>
                      el.child(div().pl(6).text_size(10.5).text_color(t.dim).child(opt.description))
                    )
                )
              )
            );
          }

          const row = h_flex().pt(3).gap(6);
          if (!ask.options || ask.options.length === 0) {
            row.child(
              this.btn(t, `app-${it.id}`, "Approve", true, (cx) =>
                this.act(cx, {
                  apiPath: `/api/inbox/${encodeURIComponent(it.id)}/reply`,
                  body: { action: "approve" },
                  cliFallback: ["inbox", "reply", it.id, "--approve", "--by", "herdr"],
                })
              )
            );
            row.child(
              this.btn(t, `rej-${it.id}`, "Reject", false, (cx) =>
                this.act(cx, {
                  apiPath: `/api/inbox/${encodeURIComponent(it.id)}/reply`,
                  body: { action: "reject" },
                  cliFallback: ["inbox", "reply", it.id, "--reject", "--by", "herdr"],
                })
              )
            );
          }
          row.child(
            this.btn(t, `rep-${it.id}`, "Reply...", false, (cx) => {
              this.replyTarget = this.replyTarget === it.id ? null : it.id;
              this.replyText = "";
              this.replyInput.set_value("");
              if (this.replyTarget) this.replyInput.focus();
              cx.notify();
            })
          );
          row.child(
            this.btn(t, `dis-${it.id}`, "Dismiss", false, (cx) =>
              this.act(cx, {
                apiPath: `/api/inbox/${encodeURIComponent(it.id)}/dismiss`,
                cliFallback: ["inbox", "dismiss", it.id, "--by", "herdr"],
              })
            )
          );
          card.child(row);

          if (this.replyTarget === it.id) {
            card.child(
              h_flex()
                .pt(3)
                .gap(6)
                .child(
                  Input.new(this.replyInput)
                    .flex_1()
                    .h(26)
                    .px(8)
                    .rounded(5)
                    .border_1()
                    .border_color(t.accent)
                    .bg(t.background)
                    .text_size(11.5)
                    .text_color(t.foreground)
                )
                .child(this.btn(t, `send-rep-${it.id}`, "Send", true, (cx) => this.submitReply(cx)))
            );
          }
        }
        return card;
      })
    );
  }

  renderBoard(t, cx) {
    const filters = ["all", "open", "claimed", "verify", "done"];
    const filtered = this.boardFilter === "all"
      ? this.board
      : this.board.filter((x) => x.status === this.boardFilter);

    const filterRow = h_flex().gap(4).children(
      filters.map((f) =>
        this.btn(
          t,
          `bf-${f}`,
          f === "all" ? `All (${this.board.length})` : f[0].toUpperCase() + f.slice(1),
          this.boardFilter === f,
          (cx) => {
            this.boardFilter = f;
            cx.notify();
          }
        )
      )
    );

    if (filtered.length === 0) {
      return v_flex()
        .gap(10)
        .child(filterRow)
        .child(div().p(12).text_size(12).text_color(t.dim).child("No specs match this filter."));
    }

    return v_flex()
      .gap(8)
      .child(filterRow)
      .children(
        filtered.map((it) => {
          const rc = riskColors(it.risk || "low", t);
          const expanded = this.expandedBoard.has(it.id);
          const card = v_flex()
            .id(`board-${it.id}`)
            .p(10)
            .gap(5)
            .rounded(8)
            .bg(t.raised)
            .border_1()
            .border_color(t.input)
            .child(
              h_flex()
                .gap(6)
                .items_center()
                .child(div().px(5).py(1).rounded(4).bg(t.background).text_color(t.accent).text_size(10).font_semibold().child(it.status))
                .child(div().px(5).py(1).rounded(4).bg(rc.bg).text_color(rc.fg).text_size(10).font_semibold().child((it.risk || "low").toUpperCase()))
                .child(div().flex_1().truncate().text_size(12.5).font_semibold().text_color(t.foreground).child(it.title))
                .child(div().text_size(10).text_color(t.dim).child(it.id))
            )
            .child(div().truncate().text_size(10.5).text_color(t.muted).child(`oracle: ${it.oracle}`));

          if (it.claim) {
            card.child(div().text_size(10.5).text_color(t.working || t.accent).child(`claimed by ${it.claim.owner} (${ttlText(it.claim)} left)`));
          }
          if (expanded) {
            if (it.spec) {
              card.child(div().p(6).rounded(5).bg(t.background).text_size(10.5).text_color(t.muted).child(it.spec));
            }
            if (it.paths && it.paths.length > 0) {
              card.child(div().text_size(10.5).text_color(t.dim).child(`paths: ${it.paths.join(", ")}`));
            }
            if (it.summary) {
              card.child(div().text_size(10.5).text_color(t.muted).child(`summary: ${it.summary}`));
            }
            if (it.evidence) {
              card.child(div().p(6).rounded(5).bg(t.background).text_size(10.5).text_color(t.done || t.accent).child(`evidence: ${it.evidence}`));
            }
          }

          const actions = h_flex().pt(3).gap(6);
          actions.child(
            this.btn(t, `bd-exp-${it.id}`, expanded ? "Less" : "Details", false, (cx) => {
              if (expanded) this.expandedBoard.delete(it.id);
              else this.expandedBoard.add(it.id);
              cx.notify();
            })
          );
          if (it.status === "claimed" || it.status === "verify" || it.status === "needs-human" || it.status === "failed") {
            actions.child(
              this.btn(t, `rel-${it.id}`, "Release Open", false, (cx) =>
                this.act(cx, {
                  apiPath: `/api/board/${encodeURIComponent(it.id)}/release`,
                  body: { status: "open", force: false },
                  cliFallback: ["board", "release", it.id, "--status", "open"],
                })
              )
            );
          }
          if (it.status === "verify" || it.status === "needs-human") {
            actions.child(
              this.btn(t, `done-${it.id}`, "Mark Done", true, (cx) =>
                this.act(cx, {
                  apiPath: `/api/board/${encodeURIComponent(it.id)}/release`,
                  body: { status: "done", force: true },
                  cliFallback: ["board", "release", it.id, "--status", "done", "--force"],
                })
              )
            );
          }
          card.child(actions);
          return card;
        })
      );
  }

  mergedFleet() {
    const byId = {};
    for (const fp of this.fleet) {
      if (fp && fp.id) byId[fp.id] = { ...fp };
    }
    // Enrich with live in-process Herdr terminals/panes (zero subprocesses).
    const paneByTerm = {};
    for (const p of panes()) {
      if (p.terminal) paneByTerm[p.terminal] = p;
    }
    for (const term of terminals()) {
      const id = `hc:${term.address}`;
      const p = paneByTerm[term.address];
      const labels = term.labels || {};
      const existing = byId[id] || {};
      byId[id] = {
        ...existing,
        id,
        backend: "hc",
        harness: existing.harness || (p && p.program && p.program.name) || term.name || "terminal",
        label: existing.label || labels.termctl_job || (p && p.name) || "",
        title: existing.title || (p && p.title) || term.address,
        folder: existing.folder || (p && p.cwd) || "",
        status: term.status || (p && p.status) || existing.status || "idle",
        hasPane: Boolean(p),
      };
    }
    return Object.values(byId).sort((a, b) => (a.id || "").localeCompare(b.id || ""));
  }

  renderNoteCard(t) {
    if (!this.notePreview) return null;
    const np = this.notePreview;
    return v_flex()
      .p(9)
      .gap(5)
      .rounded(8)
      .bg(t.background)
      .border_1()
      .border_color(t.accent)
      .child(
        h_flex()
          .items_center()
          .gap(6)
          .child(div().flex_1().truncate().text_size(11).font_semibold().text_color(t.foreground).child(np.title || shortPath(np.path)))
          .child(this.btn(t, "close-note", "Close", false, (cx) => {
            this.notePreview = null;
            cx.notify();
          }))
      )
      .child(div().text_size(10).text_color(t.dim).child(shortPath(np.path)))
      .child(
        div()
          .text_size(10.5)
          .text_color(np.err ? (t.red || t.blocked || t.accent) : t.muted)
          .child(np.loading ? "Loading note..." : np.err ? np.err : (np.text || "(empty)").slice(0, 2600))
      );
  }

  renderPaneRow(t, cx, fp, opts = {}) {
    const isHc = fp.id && fp.id.startsWith("hc:");
    const isCoord = this.coordinators.some((c) => c.pane === fp.id);
    const label = fp.label || fp.title || fp.harness;
    return v_flex()
      .id(`fleet-${opts.keyPrefix || ""}${fp.id}`)
      .p(8)
      .gap(4)
      .rounded(7)
      .bg(t.raised)
      .border_1()
      .border_color(this.previewPane?.id === fp.id ? t.accent : t.input)
      .cursor_pointer()
      .on_click((_e, cx) => this.openPanePreview(cx, fp))
      .child(
        h_flex()
          .gap(6)
          .items_center()
          .child(div().flex_1().truncate().text_size(12).font_medium().text_color(t.foreground).child(`${label} · ${fp.harness}`))
          .when(isCoord, (el) =>
            el.child(div().px(5).py(1).rounded(4).bg(t.accent).text_size(9.5).font_semibold().text_color(t.background).child("META"))
          )
          .child(div().px(5).py(1).rounded(4).bg(t.background).text_size(10).text_color(t.muted).child(fp.status || "idle"))
      )
      .child(
        h_flex()
          .gap(5)
          .items_center()
          .child(div().flex_1().truncate().text_size(10).text_color(t.dim).child(`${fp.id}${fp.folder ? ` · ${shortPath(fp.folder)}` : ""}`))
          .when(isHc, (el) =>
            el
              .child(this.btn(t, `ff-${opts.keyPrefix || ""}${fp.id}`, "Focus", false, () => this.focusPaneTarget(fp.id)))
              .child(this.btn(t, `fp-${opts.keyPrefix || ""}${fp.id}`, "Peek", false, () => this.peekPaneTarget(fp.id)))
          )
          .child(
            this.btn(t, `fc-${opts.keyPrefix || ""}${fp.id}`, isCoord ? "Coord Off" : "Coord On", false, (cx) =>
              this.act(cx, {
                apiPath: "/api/coordinators/toggle",
                body: { pane: fp.id, active: !isCoord, project: fp.folder || "" },
              })
            )
          )
      );
  }

  renderCoordNode(t, cx, c, paneById, claimedPane, claimedScopeIds, visited, depth = 0) {
    if (!c || !c.pane || visited.has(c.pane)) return null;
    visited.add(c.pane);
    claimedPane.add(c.pane);
    const isLead = Boolean(c.lead);
    const gold = t.ansi3 || t.working || t.accent;
    const teal = t.ansi6 || t.accent;
    const badgeColor = isLead ? gold : teal;
    const badgeText = isLead ? "★ LEAD" : "SUB-COORD";
    const displayName = this.coordDisplayName(c);
    const fp = paneById[c.pane] || { id: c.pane, harness: "coord", title: displayName, folder: c.project };
    const isStageHere = this.stageMode && this.stagePane === c.pane;
    const parentCoord = c.parent ? this.coordinators.find((x) => x && x.pane === c.parent) : null;
    const childCoords = this.coordinators.filter((x) => x && x.pane !== c.pane && x.parent === c.pane && !visited.has(x.pane));
    const childScopes = this.scopes.filter((s) => s && s.owner === c.pane && !claimedScopeIds.has(s.id));
    for (const s of childScopes) {
      claimedScopeIds.add(s.id);
      if (s.pane) claimedPane.add(s.pane);
    }

    return v_flex()
      .gap(5)
      .child(
        v_flex()
          .p(9)
          .gap(5)
          .rounded(8)
          .bg(withAlpha(badgeColor, isLead ? "16" : "10", t.raised))
          .border_1()
          .border_color(badgeColor)
          .child(
            h_flex()
              .gap(6)
              .items_center()
              .child(div().flex_none().px(5).py(1).rounded(4).bg(badgeColor).text_size(9.5).font_semibold().text_color(t.background).child(badgeText))
              .child(div().flex_1().truncate().text_size(11.5).font_semibold().text_color(t.foreground).child(displayName && displayName !== c.pane ? `${displayName} · ${c.pane}` : c.pane))
              .when(c.pane.startsWith("hc:"), (el) => el.child(this.btn(t, `mc-f-${depth}-${c.pane}`, "→ Jump", isLead, () => this.focusPaneTarget(c.pane))))
          )
          .when(Boolean(c.project) || Boolean(c.parent), (el) =>
            el.child(
              div()
                .truncate()
                .text_size(10)
                .text_color(t.dim)
                .child([
                  c.project ? shortPath(c.project) : "",
                  c.parent ? `↑ ${parentCoord ? this.coordDisplayName(parentCoord) : c.parent}` : "",
                ].filter(Boolean).join(" · "))
            )
          )
          .child(
            h_flex()
              .gap(4)
              .flex_wrap()
              .child(this.btn(t, `mc-st-${depth}-${c.pane}`, isStageHere ? "Exit Stage" : "Stage", isStageHere, (cx) => this.toggleStageMode(cx, c.pane)))
              .when(!isLead, (el) =>
                el.child(this.btn(t, `mc-ld-${depth}-${c.pane}`, "★ Set Lead", false, (cx) =>
                  this.act(cx, { apiPath: "/api/coordinators/toggle", body: { pane: c.pane, active: true, lead: true } })
                ))
              )
              .when(Boolean(c.note), (el) =>
                el.child(this.btn(t, `mc-n-${depth}-${c.pane}`, "Note", false, (cx) => this.openNotePreview(cx, c.note, `Note: ${displayName}`)))
              )
              .child(this.btn(t, `mc-r-${depth}-${c.pane}`, "Screen", false, (cx) => this.openPanePreview(cx, fp)))
              .child(this.btn(t, `mc-o-${depth}-${c.pane}`, "Off", false, (cx) => {
                if (this.stageMode && this.stagePane === c.pane) this.exitStageLayout();
                this.act(cx, { apiPath: "/api/coordinators/toggle", body: { pane: c.pane, active: false } });
              }))
          )
      )
      .when(childCoords.length > 0 || childScopes.length > 0, (el) =>
        el.child(
          v_flex()
            .pl(12)
            .gap(5)
            .children(childCoords.map((child) => this.renderCoordNode(t, cx, child, paneById, claimedPane, claimedScopeIds, visited, depth + 1)).filter(Boolean))
            .children(
              childScopes.map((s) => {
                const childTasks = this.tasks.filter((tk) => tk.owner === s.pane || tk.scope === s.id);
                return this.renderScopeCard(t, cx, s, childTasks, paneById, claimedPane);
              })
            )
        )
      );
  }

  renderFleetTree(t, cx, allPanes, opts = {}) {
    const includeOthers = opts.includeOtherPanes !== false;
    const skipFocusedSingleCoord = Boolean(opts.skipFocusedSingleCoord);
    const { focusedHc } = this.focusedPaneContext();
    const paneById = {};
    for (const p of allPanes) paneById[p.id] = p;
    const claimedPane = new Set();
    const claimedScopeIds = new Set();
    const visited = new Set();
    const sections = [];

    const onlyOneAndFocused =
      skipFocusedSingleCoord &&
      this.coordinators.length === 1 &&
      Boolean(focusedHc) &&
      this.coordinators[0]?.pane === focusedHc;

    if (onlyOneAndFocused) {
      const primary = this.coordinators[0];
      if (primary && primary.pane) {
        claimedPane.add(primary.pane);
        visited.add(primary.pane);
        const childScopes = this.scopes.filter((s) => s && s.owner === primary.pane);
        if (childScopes.length > 0) {
          sections.push(
            v_flex()
              .gap(6)
              .child(div().text_size(10.5).font_semibold().text_color(t.muted).child(`DELEGATION TREE (${childScopes.length})`))
              .children(
                childScopes.map((s) => {
                  claimedScopeIds.add(s.id);
                  if (s.pane) claimedPane.add(s.pane);
                  const childTasks = this.tasks.filter((tk) => tk.owner === s.pane || tk.scope === s.id);
                  return this.renderScopeCard(t, cx, s, childTasks, paneById, claimedPane);
                })
              )
          );
        }
      }
    } else if (this.coordinators.length > 0) {
      const coordPaneSet = new Set(this.coordinators.map((c) => c && c.pane).filter(Boolean));
      const roots = this.coordinators.filter((c) => c && c.pane && (!c.parent || !coordPaneSet.has(c.parent)));
      const nodes = [];
      for (const r of roots) {
        const node = this.renderCoordNode(t, cx, r, paneById, claimedPane, claimedScopeIds, visited, 0);
        if (node) nodes.push(node);
      }
      // Fallback for any disconnected/cyclic entry.
      for (const c of this.coordinators) {
        if (c && c.pane && !visited.has(c.pane)) {
          const node = this.renderCoordNode(t, cx, c, paneById, claimedPane, claimedScopeIds, visited, 0);
          if (node) nodes.push(node);
        }
      }
      if (nodes.length > 0) {
        const gold = t.ansi3 || t.working || t.accent;
        sections.push(
          v_flex()
            .gap(6)
            .child(div().text_size(10.5).font_semibold().text_color(gold).child(`ROUTING TREE (${this.coordinators.length})`))
            .children(nodes)
        );
      }
    }

    const orphanScopes = this.scopes.filter((s) => s && !claimedScopeIds.has(s.id));
    if (orphanScopes.length > 0) {
      sections.push(
        v_flex()
          .gap(6)
          .child(div().text_size(10.5).font_semibold().text_color(t.muted).child(`AREA LEADS (${orphanScopes.length})`))
          .children(
            orphanScopes.map((s) => {
              claimedScopeIds.add(s.id);
              if (s.pane) claimedPane.add(s.pane);
              const childTasks = this.tasks.filter((tk) => tk.owner === s.pane || tk.scope === s.id);
              return this.renderScopeCard(t, cx, s, childTasks, paneById, claimedPane);
            })
          )
      );
    }

    const otherPanes = includeOthers ? allPanes.filter((p) => !claimedPane.has(p.id)) : [];
    if (otherPanes.length > 0) {
      sections.push(
        v_flex()
          .gap(5)
          .child(div().text_size(10.5).font_semibold().text_color(t.dim).child(`OTHER PANES (${otherPanes.length})`))
          .children(otherPanes.map((fp) => this.renderPaneRow(t, cx, fp, { keyPrefix: "oth-" })))
      );
    }

    if (sections.length === 0) {
      return div().p(14).text_size(12).text_color(t.dim).child("No active coordinators, scopes, or panes found.");
    }
    return v_flex().gap(10).children(sections);
  }

  renderScopeCard(t, cx, s, childTasks, paneById, claimedPane) {
    const isHc = s.pane && s.pane.startsWith("hc:");
    const fp = paneById[s.pane] || { id: s.pane, harness: s.harness || "agent", title: s.name, folder: s.project };
    return v_flex()
      .gap(4)
      .child(
        v_flex()
          .p(8)
          .gap(4)
          .rounded(7)
          .bg(t.raised)
          .border_1()
          .border_color(s.has_dialog ? (t.red || t.blocked || t.accent) : t.input)
          .child(
            h_flex()
              .gap(5)
              .items_center()
              .child(div().px(5).py(1).rounded(4).bg(t.background).text_color(t.accent).text_size(9.5).font_semibold().child(s.badge || (s.sub_depth >= 1 ? "LEAD" : "SCOPE")))
              .child(div().flex_1().truncate().text_size(12).font_medium().text_color(t.foreground).child(`${s.name} · ${s.harness || "agent"}`))
              .child(div().text_size(10).text_color(t.dim).child(s.state))
          )
          .when(Boolean(s.last_progress), (el) => el.child(div().truncate().text_size(10.5).text_color(t.muted).child(s.last_progress)))
          .child(
            h_flex()
              .gap(5)
              .when(isHc, (el) =>
                el
                  .child(this.btn(t, `sc-f-${s.id}`, "Focus", false, () => this.focusPaneTarget(s.pane)))
                  .child(this.btn(t, `sc-p-${s.id}`, "Peek", false, () => this.peekPaneTarget(s.pane)))
              )
              .when(Boolean(s.note), (el) =>
                el.child(this.btn(t, `sc-n-${s.id}`, "Note", false, (cx) => this.openNotePreview(cx, s.note, `Note: ${s.name}`)))
              )
              .when(Boolean(s.pane), (el) =>
                el.child(this.btn(t, `sc-r-${s.id}`, "Screen", false, (cx) => this.openPanePreview(cx, fp)))
              )
          )
      )
      .when(childTasks.length > 0, (el) =>
        el.child(
          v_flex().pl(12).gap(3).children(
            childTasks.map((tk) => {
              if (tk.pane) claimedPane.add(tk.pane);
              const isTkHc = tk.pane && tk.pane.startsWith("hc:");
              return h_flex()
                .id(`tk-${tk.id}`)
                .px(7)
                .py(5)
                .gap(5)
                .items_center()
                .rounded(5)
                .bg(t.background)
                .border_1()
                .border_color(tk.has_dialog ? (t.red || t.blocked || t.accent) : t.border)
                .child(div().flex_1().truncate().text_size(10.5).text_color(t.foreground).child(`${tk.id}: ${tk.title}`))
                .child(div().text_size(9.5).text_color(t.dim).child(tk.status))
                .when(isTkHc, (e2) => e2.child(this.btn(t, `tk-p-${tk.id}`, "Peek", false, () => this.peekPaneTarget(tk.pane))));
            })
          )
        )
      );
  }

  renderFleet(t, cx) {
    const allPanes = this.mergedFleet();
    const modeRow = h_flex().gap(5).items_center()
      .child(this.btn(t, "fm-tree", "Tree", this.fleetMode === "tree", (cx) => { this.fleetMode = "tree"; cx.notify(); }))
      .child(this.btn(t, "fm-all", `All Panes (${allPanes.length})`, this.fleetMode === "all", (cx) => { this.fleetMode = "all"; cx.notify(); }));

    const body = this.fleetMode === "tree"
      ? this.renderFleetTree(t, cx, allPanes)
      : v_flex().gap(6).children(allPanes.map((fp) => this.renderPaneRow(t, cx, fp)));

    const noteCard = this.renderNoteCard(t);

    return v_flex()
      .gap(8)
      .child(modeRow)
      .when(Boolean(noteCard), (el) => el.child(noteCard))
      .child(body)
      .when(Boolean(this.previewPane), (el) =>
        el.child(
          v_flex()
            .p(9)
            .gap(6)
            .rounded(8)
            .bg(t.background)
            .border_1()
            .border_color(t.input)
            .child(
              h_flex()
                .gap(5)
                .items_center()
                .child(div().flex_1().truncate().text_size(11).font_semibold().text_color(t.foreground).child(`Screen: ${this.previewPane.id}`))
                .child(this.btn(t, "int-preview", "Interrupt", false, (cx) => this.interruptPane(cx, this.previewPane.id)))
                .child(this.btn(t, "close-preview", "Close", false, (cx) => {
                  this.previewPane = null;
                  this.previewLines = [];
                  cx.notify();
                }))
            )
            .child(
              v_flex()
                .gap(1)
                .children(this.previewLines.map((line) => div().text_size(10).text_color(t.muted).child(line || " ")))
            )
            .child(
              h_flex()
                .pt(3)
                .gap(6)
                .child(
                  Input.new(this.sendInput)
                    .flex_1()
                    .h(26)
                    .px(8)
                    .rounded(5)
                    .border_1()
                    .border_color(t.input)
                    .bg(t.raised)
                    .text_size(11.5)
                    .text_color(t.foreground)
                )
                .child(this.btn(t, "fleet-send", "Send", true, (cx) => this.submitPaneSend(cx)))
            )
        )
      );
  }

  renderCoordCard(t, cx, opts = {}) {
    const allPanes = this.mergedFleet();
    const pendingCount = this.inbox.filter((x) => x.status === "pending").length;
    const blockedCount = this.tasks.filter((tk) => tk && (tk.has_dialog || tk.status === "blocked")).length;
    const activeTasks = this.tasks.filter((tk) => tk && (tk.status === "running" || tk.status === "waiting" || tk.status === "blocked")).length;
    const { foc, focusedHc, focusedPaneInfo } = this.focusedPaneContext();
    const leadCoord = this.leadCoordinator();
    const primaryCoord = this.primaryCoordinator();
    const focusedCoord = focusedHc ? this.coordinators.find((c) => c && c.pane === focusedHc) : null;
    const focusedScope = focusedHc ? this.scopes.find((s) => s && s.pane === focusedHc) : null;
    const focusedTask = focusedHc ? this.tasks.find((tk) => tk && tk.pane === focusedHc) : null;

    const shortLabel = (hcID, pInfo) => {
      if (!hcID) return "";
      const prog = (pInfo && pInfo.program && (pInfo.program.key || pInfo.program.name)) || "";
      return prog ? `${prog} · ${hcID}` : hcID;
    };
    const focusedLabel = shortLabel(focusedHc, focusedPaneInfo);
    const targetPaneId = focusedHc || (allPanes[0] && allPanes[0].id) || "";
    const targetFolder = (foc && foc.cwd) || (allPanes.find((p) => p.id === targetPaneId)?.folder) || "";
    const targetName = targetFolder ? shortPath(targetFolder).replace(/\/+$/, "").split("/").pop() : "";
    const gold = t.ansi3 || t.working || t.accent;
    const teal = t.ansi6 || t.accent;
    const stageLabel = this.stageMode ? "Exit Stage" : "Stage View";
    const coordCount = this.coordinators.length;
    const kpiLine = `${coordCount} coord · ${this.scopes.length} leads · ${activeTasks} tasks · ${blockedCount} blocked · ${pendingCount} asks`;

    // State A1: actively viewing the global Lead Meta-Coordinator (router).
    if (focusedCoord && focusedCoord.lead) {
      const displayName = this.coordDisplayName(focusedCoord);
      return v_flex()
        .id("coord-card")
        .p(opts.wide ? 11 : 10)
        .gap(6)
        .rounded(8)
        .bg(withAlpha(gold, "1c", t.raised))
        .border_2()
        .border_color(gold)
        .child(
          h_flex()
            .gap(6)
            .items_center()
            .child(div().flex_none().px(6).py(2).rounded(4).bg(gold).text_size(9.5).font_semibold().text_color(t.background).child("★ LEAD ROUTER"))
            .child(div().flex_1().truncate().text_size(opts.wide ? 12.5 : 11.5).font_semibold().text_color(t.foreground).child(`${displayName || "Router"} · THIS PANE`))
            .when(!opts.wide, (el) => el.child(this.btn(t, "open-mission-btn", "★ Mission", false, () => this.openMissionTab())))
        )
        .child(div().truncate().text_size(10.5).text_color(t.muted).child(kpiLine))
        .child(
          h_flex()
            .gap(5)
            .flex_wrap()
            .items_center()
            .child(this.btn(t, "coord-stage-btn", stageLabel, this.stageMode && this.stagePane === focusedCoord.pane, (cx) => this.toggleStageMode(cx, focusedCoord.pane)))
            .when(Boolean(focusedCoord.note), (e2) =>
              e2.child(this.btn(t, "coord-note-btn", "Note", false, (cx) => this.openNotePreview(cx, focusedCoord.note, `Router Note: ${displayName}`)))
            )
            .child(this.btn(t, "coord-unlead-btn", "Unset Lead", false, (cx) =>
              this.act(cx, { apiPath: "/api/coordinators/toggle", body: { pane: focusedCoord.pane, active: true, lead: false } })
            ))
            .child(div().flex_1())
            .child(
              this.btn(t, "coord-off-btn", "Off", false, (cx) => {
                if (this.stageMode && this.stagePane === focusedCoord.pane) this.exitStageLayout();
                this.act(cx, { apiPath: "/api/coordinators/toggle", body: { pane: focusedCoord.pane, active: false } });
              })
            )
        )
        .child(div().truncate().text_size(10).text_color(t.dim).child(`${focusedCoord.pane}${focusedCoord.project ? ` · ${shortPath(focusedCoord.project)}` : ""}`));
    }

    // State A2: actively viewing a Sub-Coordinator pane.
    if (focusedCoord) {
      const displayName = this.coordDisplayName(focusedCoord);
      const parentObj = focusedCoord.parent ? this.coordinators.find((x) => x && x.pane === focusedCoord.parent) : null;
      const canAttachLead = Boolean(leadCoord && leadCoord.pane !== focusedCoord.pane && focusedCoord.parent !== leadCoord.pane);
      return v_flex()
        .id("coord-card")
        .p(opts.wide ? 11 : 10)
        .gap(6)
        .rounded(8)
        .bg(withAlpha(teal, "1a", t.raised))
        .border_2()
        .border_color(teal)
        .child(
          h_flex()
            .gap(6)
            .items_center()
            .child(div().flex_none().px(6).py(2).rounded(4).bg(teal).text_size(9.5).font_semibold().text_color(t.background).child("★ SUB-COORD"))
            .child(div().flex_1().truncate().text_size(opts.wide ? 12.5 : 11.5).font_semibold().text_color(t.foreground).child(`${displayName || focusedCoord.pane} · THIS PANE`))
            .when(!opts.wide, (el) => el.child(this.btn(t, "open-mission-btn", "★ Mission", false, () => this.openMissionTab())))
        )
        .child(
          div()
            .truncate()
            .text_size(10.5)
            .text_color(t.muted)
            .child(focusedCoord.parent ? `↑ Reports to ${parentObj ? this.coordDisplayName(parentObj) : focusedCoord.parent} (${focusedCoord.parent})` : "Top-level workspace coordinator")
        )
        .child(
          h_flex()
            .gap(4)
            .flex_wrap()
            .items_center()
            .child(this.btn(t, "coord-stage-btn", stageLabel, this.stageMode && this.stagePane === focusedCoord.pane, (cx) => this.toggleStageMode(cx, focusedCoord.pane)))
            .child(this.btn(t, "coord-setlead-btn", "★ Set as Lead", true, (cx) =>
              this.act(cx, { apiPath: "/api/coordinators/toggle", body: { pane: focusedCoord.pane, active: true, lead: true } })
            ))
            .when(canAttachLead, (el) =>
              el.child(this.btn(t, "coord-attach-btn", "Attach → Lead", false, (cx) =>
                this.act(cx, { apiPath: "/api/coordinators/toggle", body: { pane: focusedCoord.pane, active: true, parent: leadCoord.pane } })
              ))
            )
            .when(Boolean(focusedCoord.parent), (el) =>
              el.child(this.btn(t, "coord-detach-btn", "Detach Parent", false, (cx) =>
                this.act(cx, { apiPath: "/api/coordinators/toggle", body: { pane: focusedCoord.pane, active: true, parent: "" } })
              ))
            )
            .when(Boolean(focusedCoord.note), (el) =>
              el.child(this.btn(t, "coord-note-btn", "Note", false, (cx) => this.openNotePreview(cx, focusedCoord.note, `Note: ${displayName}`)))
            )
            .child(div().flex_1())
            .child(
              this.btn(t, "coord-off-btn", "Off", false, (cx) => {
                if (this.stageMode && this.stagePane === focusedCoord.pane) this.exitStageLayout();
                this.act(cx, { apiPath: "/api/coordinators/toggle", body: { pane: focusedCoord.pane, active: false } });
              })
            )
        )
        .when(Boolean(leadCoord && leadCoord.pane !== focusedCoord.pane), (el) =>
          el.child(
            h_flex()
              .p(6)
              .gap(6)
              .items_center()
              .rounded(6)
              .bg(withAlpha(gold, "18", t.background))
              .border_1()
              .border_color(gold)
              .child(div().flex_1().truncate().text_size(10.5).font_semibold().text_color(t.foreground).child(`★ Lead Router: ${this.coordDisplayName(leadCoord)}`))
              .child(this.btn(t, "coord-jump-lead-btn", "→ Lead", true, () => this.focusPaneTarget(leadCoord.pane)))
          )
        );
    }

    // Determine role label for a non-coordinator pane.
    let roleSummary = `Viewing: ${focusedLabel || "unfocused"} · Normal (silent hook)`;
    if (focusedScope) {
      roleSummary = `AREA LEAD (${focusedScope.name}) · ${focusedHc}`;
    } else if (focusedTask) {
      roleSummary = `MANAGED (${focusedTask.id}) · ${focusedHc}`;
    }

    // State B: viewing an Area Lead / Managed Worker / Normal pane while coordinators exist elsewhere.
    if (primaryCoord) {
      const primaryIsLead = Boolean(leadCoord);
      const jumpColor = primaryIsLead ? gold : teal;
      const jumpTitle = primaryIsLead ? `★ Lead Router: ${this.coordDisplayName(leadCoord)}` : `★ Active Coord: ${this.coordDisplayName(primaryCoord)}`;
      const jumpBtnLabel = primaryIsLead ? "→ Lead" : "→ Jump";
      return v_flex()
        .id("coord-card")
        .p(opts.wide ? 11 : 9)
        .gap(6)
        .rounded(8)
        .bg(t.raised)
        .border_1()
        .border_color(t.input)
        .child(
          h_flex()
            .gap(6)
            .items_center()
            .child(div().size(7).rounded(4).bg(focusedScope ? teal : t.dim))
            .child(div().flex_1().truncate().text_size(10.5).text_color(t.muted).child(roleSummary))
            .when(!opts.wide, (el) => el.child(this.btn(t, "open-mission-btn", "★ Mission", false, () => this.openMissionTab())))
        )
        .when(Boolean(focusedHc), (el) =>
          el.child(
            h_flex()
              .gap(5)
              .flex_wrap()
              .child(
                this.btn(t, "coord-add-sub-btn", "+ Sub-Coord Here", false, (cx) =>
                  this.act(cx, {
                    apiPath: "/api/coordinators/toggle",
                    body: {
                      pane: focusedHc,
                      active: true,
                      name: targetName,
                      project: targetFolder,
                      ...(leadCoord ? { parent: leadCoord.pane } : {}),
                    },
                  })
                )
              )
              .child(
                this.btn(t, "coord-make-lead-btn", "★ Make Lead", false, (cx) =>
                  this.act(cx, {
                    apiPath: "/api/coordinators/toggle",
                    body: { pane: focusedHc, active: true, lead: true, name: targetName, project: targetFolder },
                  })
                )
              )
          )
        )
        .child(
          v_flex()
            .p(7)
            .gap(5)
            .rounded(6)
            .bg(withAlpha(jumpColor, "18", t.background))
            .border_1()
            .border_color(jumpColor)
            .child(
              h_flex()
                .gap(6)
                .items_center()
                .child(div().flex_1().truncate().text_size(11).font_semibold().text_color(t.foreground).child(jumpTitle))
                .child(this.btn(t, "coord-jump-btn", jumpBtnLabel, true, () => this.focusPaneTarget(primaryCoord.pane)))
            )
            .child(
              h_flex()
                .gap(5)
                .items_center()
                .child(this.btn(t, "coord-stage-btn", stageLabel, this.stageMode && this.stagePane === primaryCoord.pane, (cx) => this.toggleStageMode(cx, primaryCoord.pane)))
                .child(div().flex_1())
                .child(
                  this.btn(t, "coord-off-btn", "Off", false, (cx) => {
                    if (this.stageMode && this.stagePane === primaryCoord.pane) this.exitStageLayout();
                    this.act(cx, { apiPath: "/api/coordinators/toggle", body: { pane: primaryCoord.pane, active: false } });
                  })
                )
            )
        )
        .child(div().truncate().text_size(10).text_color(t.dim).child(kpiLine));
    }

    // State C: no coordinators active.
    return v_flex()
      .id("coord-card")
      .p(opts.wide ? 11 : 9)
      .gap(6)
      .rounded(8)
      .bg(t.raised)
      .border_1()
      .border_color(t.input)
      .child(
        h_flex()
          .gap(6)
          .items_center()
          .child(div().size(7).rounded(4).bg(focusedScope ? teal : t.dim))
          .child(
            div()
              .flex_1()
              .truncate()
              .text_size(opts.wide ? 12.5 : 11.5)
              .font_semibold()
              .text_color(t.muted)
              .child(focusedScope || focusedTask ? roleSummary : `○ Off · ${focusedLabel || targetPaneId || "no pane"}`)
          )
          .when(!opts.wide, (el) => el.child(this.btn(t, "open-mission-btn", "★ Mission", false, () => this.openMissionTab())))
      )
      .child(div().truncate().text_size(10.5).text_color(t.muted).child(kpiLine))
      .when(Boolean(targetPaneId), (el) =>
        el.child(
          h_flex()
            .gap(5)
            .flex_wrap()
            .child(
              this.btn(t, "coord-lead-on-btn", `★ Start as Lead Router (${targetPaneId})`, true, (cx) =>
                this.act(cx, {
                  apiPath: "/api/coordinators/toggle",
                  body: { pane: targetPaneId, active: true, lead: true, name: targetName, project: targetFolder },
                })
              )
            )
            .child(
              this.btn(t, "coord-on-btn", "Turn On Coord", false, (cx) =>
                this.act(cx, {
                  apiPath: "/api/coordinators/toggle",
                  body: { pane: targetPaneId, active: true, name: targetName, project: targetFolder },
                })
              )
            )
        )
      );
  }

  renderAttentionStrip(t, cx) {
    const pending = this.inbox.filter((x) => x.status === "pending");
    if (pending.length === 0) {
      return h_flex()
        .id("attn-clear")
        .px(9)
        .py(6)
        .gap(6)
        .items_center()
        .rounded(6)
        .bg(t.raised)
        .border_1()
        .border_color(t.border)
        .child(div().size(6).rounded(3).bg(t.done || t.accent))
        .child(div().text_size(11).text_color(t.muted).child("Inbox clear · no pending dialogs or asks"));
    }
    return v_flex()
      .gap(6)
      .child(
        div()
          .text_size(10.5)
          .font_semibold()
          .text_color(t.red || t.blocked || t.accent)
          .child(`ATTENTION (${pending.length})`)
      )
      .child(this.renderInbox(t, cx));
  }

  renderPulse(t, cx) {
    const p = this.pulse;
    if (!this.serverInfo || !this.serverInfo.url) {
      return div().p(12).rounded(8).bg(t.raised).text_size(11.5).text_color(t.dim).child("Local SSE server is offline; Pulse telemetry requires http://127.0.0.1:7509.");
    }
    if (!p) {
      return v_flex()
        .gap(8)
        .child(div().p(12).rounded(8).bg(t.raised).text_size(11.5).text_color(t.dim).child(this.pulseLoading ? "Loading local telemetry..." : "No telemetry loaded yet."))
        .child(this.btn(t, "pulse-load-btn", "Load Telemetry", false, (cx) => this.refreshPulse(cx)));
    }
    const errPct = ((p.error_rate || 0) * 100).toFixed(1);
    const surfaces = Object.entries(p.by_surface || {}).sort((a, b) => b[1] - a[1]);
    const errKinds = Object.entries(p.by_err_kind || {}).sort((a, b) => b[1] - a[1]);
    const herdrCounts = Object.entries(p.herdr || {}).sort((a, b) => b[1] - a[1]);
    const topCmds = Array.isArray(p.top_commands) ? p.top_commands.slice(0, 8) : [];
    const hooks = p.hooks || { total: 0, reminded: 0, silent: 0, p95_ms: 0 };
    const sse = p.sse || { sessions: 0, total_pushes: 0, avg_duration_ms: 0 };

    return v_flex()
      .gap(8)
      .child(
        h_flex()
          .gap(6)
          .items_center()
          .child(div().flex_1().text_size(10.5).font_semibold().text_color(t.muted).child("LOCAL TELEMETRY (LAST 7D)"))
          .child(this.btn(t, "pulse-refresh-btn", this.pulseLoading ? "..." : "Reload", false, (cx) => this.refreshPulse(cx)))
      )
      .child(
        h_flex()
          .gap(6)
          .child(
            v_flex().flex_1().p(8).rounded(7).bg(t.raised).border_1().border_color(t.border)
              .child(div().text_size(14).font_semibold().text_color(t.foreground).child(String(p.total || 0)))
              .child(div().text_size(9.5).text_color(t.dim).child("events"))
          )
          .child(
            v_flex().flex_1().p(8).rounded(7).bg(t.raised).border_1().border_color(t.border)
              .child(div().text_size(14).font_semibold().text_color((p.errors || 0) > 0 ? (t.yellow || t.blocked || t.accent) : (t.done || t.accent)).child(`${errPct}%`))
              .child(div().text_size(9.5).text_color(t.dim).child(`${p.errors || 0} errors`))
          )
          .child(
            v_flex().flex_1().p(8).rounded(7).bg(t.raised).border_1().border_color(t.border)
              .child(div().text_size(14).font_semibold().text_color(t.foreground).child(`${hooks.reminded || 0}/${hooks.total || 0}`))
              .child(div().text_size(9.5).text_color(t.dim).child("hooks reminded"))
          )
      )
      .when(errKinds.length > 0, (el) =>
        el.child(
          v_flex()
            .p(8)
            .gap(4)
            .rounded(7)
            .bg(t.raised)
            .border_1()
            .border_color(t.border)
            .child(div().text_size(10).font_semibold().text_color(t.muted).child("FRICTION (ERR KINDS)"))
            .children(
              errKinds.map(([k, n]) =>
                h_flex()
                  .gap(6)
                  .items_center()
                  .child(div().px(5).py(1).rounded(4).bg(t.background).text_size(10).text_color(t.yellow || t.blocked || t.accent).child(k))
                  .child(div().text_size(10.5).text_color(t.foreground).child(`${n}`))
              )
            )
        )
      )
      .when(surfaces.length > 0 || sse.sessions > 0, (el) =>
        el.child(
          v_flex()
            .p(8)
            .gap(3)
            .rounded(7)
            .bg(t.raised)
            .border_1()
            .border_color(t.border)
            .child(div().text_size(10).font_semibold().text_color(t.muted).child("SURFACES & SSE"))
            .when(surfaces.length > 0, (e2) =>
              e2.child(div().text_size(10.5).text_color(t.foreground).child(surfaces.map(([k, v]) => `${k}=${v}`).join(" · ")))
            )
            .child(div().text_size(10).text_color(t.dim).child(`SSE: ${sse.sessions || 0} sessions · ${sse.total_pushes || 0} pushes · avg ${sse.avg_duration_ms || 0}ms`))
            .when(herdrCounts.length > 0, (e2) =>
              e2.child(div().text_size(10).text_color(t.dim).child(`Herdr: ${herdrCounts.slice(0, 4).map(([k, v]) => `${k}=${v}`).join(" · ")}`))
            )
        )
      )
      .when(topCmds.length > 0, (el) =>
        el.child(
          v_flex()
            .p(8)
            .gap(4)
            .rounded(7)
            .bg(t.raised)
            .border_1()
            .border_color(t.border)
            .child(div().text_size(10).font_semibold().text_color(t.muted).child("TOP COMMANDS"))
            .child(
              h_flex()
                .gap(4)
                .text_size(9.5)
                .text_color(t.dim)
                .child(div().flex_1().child("CMD"))
                .child(div().w(34).child("CNT"))
                .child(div().w(30).child("ERR"))
                .child(div().w(44).child("P95"))
            )
            .children(
              topCmds.map((c) =>
                h_flex()
                  .gap(4)
                  .items_center()
                  .text_size(10.5)
                  .child(div().flex_1().truncate().text_color(t.foreground).child(c.cmd))
                  .child(div().w(34).text_color(t.muted).child(String(c.count)))
                  .child(div().w(30).text_color(c.errors > 0 ? (t.red || t.blocked || t.accent) : t.dim).child(String(c.errors)))
                  .child(div().w(44).text_color(t.dim).child(`${c.p95_ms}ms`))
              )
            )
        )
      );
  }

  renderCommand(t, cx) {
    const allPanes = this.mergedFleet();
    const hasHierarchy = this.coordinators.length > 0 || this.scopes.length > 0;
    const expandOthers = this.showOtherPanes || !hasHierarchy;
    const claimedPane = new Set();
    for (const c of this.coordinators) if (c && c.pane) claimedPane.add(c.pane);
    for (const s of this.scopes) if (s && s.pane) claimedPane.add(s.pane);
    for (const tk of this.tasks) if (tk && tk.pane) claimedPane.add(tk.pane);
    const otherPanes = allPanes.filter((p) => !claimedPane.has(p.id));
    const noteCard = this.renderNoteCard(t);

    return v_flex()
      .gap(8)
      .child(this.renderCoordCard(t, cx, { wide: false }))
      .child(this.renderAttentionStrip(t, cx))
      .when(Boolean(noteCard), (el) => el.child(noteCard))
      .when(hasHierarchy, (el) => el.child(this.renderFleetTree(t, cx, allPanes, { includeOtherPanes: false, skipFocusedSingleCoord: true })))
      .when(otherPanes.length > 0 && hasHierarchy, (el) =>
        el.child(
          v_flex()
            .gap(5)
            .child(
              h_flex()
                .id("toggle-other-panes")
                .items_center()
                .gap(5)
                .cursor_pointer()
                .on_click((_e, cx) => {
                  this.showOtherPanes = !this.showOtherPanes;
                  cx.notify();
                })
                .child(div().text_size(10.5).font_semibold().text_color(t.dim).child(`${expandOthers ? "▾" : "▸"} OTHER PANES (${otherPanes.length})`))
            )
            .when(expandOthers, (e2) => e2.children(otherPanes.map((fp) => this.renderPaneRow(t, cx, fp, { keyPrefix: "cmd-oth-" }))))
        )
      )
      .when(!hasHierarchy, (el) =>
        el.child(
          v_flex()
            .gap(5)
            .child(div().text_size(10.5).font_semibold().text_color(t.dim).child(`PANES (${allPanes.length})`))
            .when(allPanes.length === 0, (e2) => e2.child(div().text_size(11).text_color(t.dim).child("No active panes reported yet.")))
            .children(allPanes.map((fp) => this.renderPaneRow(t, cx, fp, { keyPrefix: "cmd-all-" })))
        )
      )
      .when(Boolean(this.previewPane), (el) =>
        el.child(
          v_flex()
            .p(9)
            .gap(6)
            .rounded(8)
            .bg(t.background)
            .border_1()
            .border_color(t.input)
            .child(
              h_flex()
                .gap(5)
                .items_center()
                .child(div().flex_1().truncate().text_size(11).font_semibold().text_color(t.foreground).child(`Screen: ${this.previewPane.id}`))
                .child(this.btn(t, "int-preview", "Interrupt", false, (cx) => this.interruptPane(cx, this.previewPane.id)))
                .child(this.btn(t, "close-preview", "Close", false, (cx) => {
                  this.previewPane = null;
                  this.previewLines = [];
                  cx.notify();
                }))
            )
            .child(v_flex().gap(1).children(this.previewLines.map((line) => div().text_size(10).text_color(t.muted).child(line || " "))))
            .child(
              h_flex()
                .pt(3)
                .gap(6)
                .child(
                  Input.new(this.sendInput)
                    .flex_1()
                    .h(26)
                    .px(8)
                    .rounded(5)
                    .border_1()
                    .border_color(t.input)
                    .bg(t.raised)
                    .text_size(11.5)
                    .text_color(t.foreground)
                )
                .child(this.btn(t, "fleet-send", "Send", true, (cx) => this.submitPaneSend(cx)))
            )
        )
      );
  }

  renderMission(t, cx) {
    const allPanes = this.mergedFleet();
    const paneById = {};
    for (const p of allPanes) paneById[p.id] = p;
    const claimedPane = new Set();
    for (const c of this.coordinators) if (c && c.pane) claimedPane.add(c.pane);
    for (const s of this.scopes) if (s && s.pane) claimedPane.add(s.pane);
    for (const tk of this.tasks) if (tk && tk.pane) claimedPane.add(tk.pane);
    const noteCard = this.renderNoteCard(t);

    const hasHierarchy = this.coordinators.length > 0 || this.scopes.length > 0;
    const otherPanes = allPanes.filter((p) => !claimedPane.has(p.id));
    const paneRows = [];
    for (let i = 0; i < otherPanes.length; i += 2) {
      const pair = otherPanes.slice(i, i + 2);
      paneRows.push(
        h_flex()
          .gap(8)
          .children(pair.map((fp) => div().flex_1().min_w(0).child(this.renderPaneRow(t, cx, fp, { keyPrefix: "ms-" }))))
          .when(pair.length === 1, (el) => el.child(div().flex_1()))
      );
    }

    return v_flex()
      .flex_1()
      .min_h(0)
      .gap(10)
      .child(this.renderCoordCard(t, cx, { wide: true }))
      .child(
        h_flex()
          .flex_1()
          .min_h(0)
          .gap(12)
          .child(
            div()
              .id("mission-left")
              .flex_1()
              .min_w(0)
              .min_h(0)
              .overflow_y_scroll()
              .child(
                v_flex()
                  .gap(10)
                  .when(Boolean(noteCard), (el) => el.child(noteCard))
                  .when(hasHierarchy, (el) =>
                    el.child(this.renderFleetTree(t, cx, allPanes, { includeOtherPanes: false, skipFocusedSingleCoord: false }))
                  )
                  .when(otherPanes.length > 0, (el) =>
                    el
                      .child(div().text_size(10.5).font_semibold().text_color(t.dim).child(`OTHER PANES (${otherPanes.length})`))
                      .children(paneRows)
                  )
                  .when(Boolean(this.previewPane), (el) =>
                    el.child(
                      v_flex()
                        .p(10)
                        .gap(6)
                        .rounded(8)
                        .bg(t.raised)
                        .border_1()
                        .border_color(t.accent)
                        .child(
                          h_flex()
                            .gap(6)
                            .items_center()
                            .child(div().flex_1().truncate().text_size(11.5).font_semibold().text_color(t.foreground).child(`Live Screen: ${this.previewPane.id}`))
                            .child(this.btn(t, "ms-int", "Interrupt", false, (cx) => this.interruptPane(cx, this.previewPane.id)))
                            .child(this.btn(t, "ms-close", "Close", false, (cx) => {
                              this.previewPane = null;
                              this.previewLines = [];
                              cx.notify();
                            }))
                        )
                        .child(v_flex().gap(1).children(this.previewLines.map((line) => div().text_size(10.5).text_color(t.muted).child(line || " "))))
                        .child(
                          h_flex()
                            .gap(6)
                            .child(
                              Input.new(this.sendInput)
                                .flex_1()
                                .h(26)
                                .px(8)
                                .rounded(5)
                                .border_1()
                                .border_color(t.input)
                                .bg(t.background)
                                .text_size(11.5)
                                .text_color(t.foreground)
                            )
                            .child(this.btn(t, "ms-send", "Send", true, (cx) => this.submitPaneSend(cx)))
                        )
                    )
                  )
              )
          )
          .child(
            div()
              .id("mission-right")
              .w(340)
              .flex_none()
              .min_h(0)
              .overflow_y_scroll()
              .child(
                v_flex()
                  .gap(10)
                  .child(this.renderAttentionStrip(t, cx))
                  .child(this.renderPulse(t, cx))
                  .child(
                    v_flex()
                      .p(9)
                      .gap(6)
                      .rounded(8)
                      .bg(t.raised)
                      .border_1()
                      .border_color(t.border)
                      .child(
                        h_flex()
                          .items_center()
                          .gap(6)
                          .child(div().flex_1().text_size(10.5).font_semibold().text_color(t.muted).child(`FACTORY BOARD (${this.board.length})`))
                      )
                      .when(this.board.length === 0, (el) => el.child(div().text_size(10.5).text_color(t.dim).child("No board specs posted.")))
                      .children(
                        this.board.slice(0, 6).map((b) =>
                          h_flex()
                            .gap(6)
                            .items_center()
                            .child(div().px(5).py(1).rounded(4).bg(t.background).text_size(9.5).text_color(t.muted).child(b.status || "open"))
                            .child(div().flex_1().truncate().text_size(10.5).text_color(t.foreground).child(b.title || b.id))
                        )
                      )
                  )
              )
          )
      );
  }

  renderRail(t, dotColor) {
    const pendingCount = this.inbox.filter((x) => x.status === "pending").length;
    const coordOn = this.coordinators.length > 0;
    const accent = t.ansi3 || t.working || t.accent;
    return v_flex()
      .id("termctl-rail")
      .size_full()
      .py(10)
      .gap(10)
      .items_center()
      .bg(t.background)
      .cursor_pointer()
      .on_click(() => this.openMissionTab())
      .child(div().size(9).rounded(5).bg(coordOn ? accent : t.dim))
      .when(pendingCount > 0, (el) =>
        el.child(
          div()
            .px(5)
            .py(2)
            .rounded(6)
            .bg(t.red || t.blocked || t.accent)
            .text_size(10)
            .font_semibold()
            .text_color(t.solid_foreground || t.foreground)
            .child(String(pendingCount))
        )
      )
      .child(div().text_size(9.5).text_color(t.dim).child(String(this.scopes.length || this.mergedFleet().length)))
      .child(div().flex_1())
      .child(div().size(6).rounded(3).bg(dotColor));
  }

  render(cx) {
    if (!checking() && this.pausedByHidden && this.isVisible()) {
      this.startStreamLoop(cx);
    }
    const t = theme();
    const banner = this.renderChannelBanner(t);
    const dotColor = this.sseConnected ? (t.done || t.accent) : this.streamMode === "watch" ? (t.yellow || t.working || t.dim) : t.dim;
    const statusLabel = this.sseConnected ? "SSE" : this.streamMode === "watch" ? "watch" : "offline";
    const isRail = this.isRailMode();
    const isMission = this.isMissionMode();

    if (isRail) {
      return v_flex()
        .id("termctl-inbox-root")
        .size_full()
        .on_size_change((size, cx) => {
          if (size && typeof size.width === "number" && Math.abs(size.width - this.panelWidth) > 4) {
            this.panelWidth = size.width;
            cx.notify();
          }
        })
        .child(this.renderRail(t, dotColor));
    }

    return v_flex()
      .id("termctl-inbox-root")
      .size_full()
      .min_h(0)
      .p(10)
      .gap(8)
      .bg(t.background)
      .text_color(t.foreground)
      .on_size_change((size, cx) => {
        if (size && typeof size.width === "number" && Math.abs(size.width - this.panelWidth) > 4) {
          this.panelWidth = size.width;
          if (this.isMissionMode()) {
            this.refreshPulse(cx);
          }
          cx.notify();
        }
      })
      .child(
        h_flex()
          .items_center()
          .gap(6)
          .child(
            div().flex_1().child(
              isMission
                ? h_flex()
                    .gap(6)
                    .items_center()
                    .child(div().text_size(13).font_semibold().text_color(t.foreground).child("★ Mission Control"))
                    .child(div().text_size(10.5).text_color(t.dim).child("Meta-Coordinator Cockpit"))
                : this.renderTabs(t, cx)
            )
          )
          .child(
            h_flex()
              .id("sse-pill")
              .gap(4)
              .px(6)
              .h(22)
              .items_center()
              .rounded(4)
              .bg(t.raised)
              .text_size(10)
              .text_color(t.muted)
              .cursor_pointer()
              .on_click((_e, cx) => {
                this.closeSSE();
                this.serverInfo = null;
                this.startStreamLoop(cx);
              })
              .child(div().size(6).rounded(3).bg(dotColor))
              .child(statusLabel)
          )
          .child(
            this.btn(t, "refresh-btn", this.loading ? "..." : "Refresh", false, (cx) => {
              this.dialogCache = {};
              this.refreshSnapshot(cx, this.tab === "command" || this.isMissionMode());
              if (this.tab === "pulse" || this.isMissionMode()) {
                this.refreshPulse(cx);
              }
            })
          )
      )
      .when(Boolean(banner), (el) => el.child(banner))
      .when(Boolean(this.err), (el) =>
        el.child(div().p(7).rounded(6).bg(t.raised).text_size(11).text_color(t.red || t.blocked || t.accent).child(this.err))
      )
      .when(isMission, (el) => el.child(this.renderMission(t, cx)))
      .when(!isMission, (el) =>
        el.child(
          div()
            .flex_1()
            .min_h(0)
            .overflow_y_scrollbar()
            .child(
              this.tab === "command"
                ? this.renderCommand(t, cx)
                : this.tab === "board"
                ? this.renderBoard(t, cx)
                : this.renderPulse(t, cx)
            )
        )
      );
  }
}
