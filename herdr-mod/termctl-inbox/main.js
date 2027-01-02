import { View, div } from "gpui-kit";
import { v_flex, h_flex, InputState } from "gpui-base";
import {
  exec,
  watchFolder,
  readTextFile,
  terminals,
  panes,
  spaces,
  focused,
  props,
  layout,
  theme,
  home,
  checking,
  notify,
  setBadge,
  shared,
  setShared,
  nextCommand,
  openOverlay,
  closeOverlay,
  window as herdrWindow,
  run,
} from "herdr";
import { parseEndpoint, openSSE } from "./sse.js";
import { arrangeFocusedTab } from "./arrange.js";
import { loadRoleContext, renderRoleDialog } from "./role_dialog.js";
import { movePaneToSpace, movePaneRelativeSpace, renderMoveSpaceDialog, pickTopMoveTarget } from "./move_space.js";
import { loadRegroupRoots, executeRegroupPlan, renderRegroupDialog } from "./regroup.js";
import {
  shortPath,
  isHttpUrl,
  resolveArtifactPath,
  readLocalTerminalTail,
  btn,
  buildClaimByPane,
  boardStatusCounts,
  detectRecommendedLens,
  findWorkspaceTab,
  lensColor,
} from "./helpers.js";
import {
  renderChannelBanner,
  renderErrorBanners,
  renderAttentionStrip,
  renderFocusedContextCard,
  renderPulse,
} from "./views_shared.js";
import {
  renderOpsSidebar,
  renderRouterSidebar,
  renderFactorySidebar,
  renderFullWorkspace,
} from "./views_workspaces.js";

const FULL_MODES = new Set(["mission", "ops", "router", "factory", "pulse"]);

export default class TermctlInbox extends View {
  init(_props, cx) {
    // Adaptive sidebar lens state ("ops" | "router" | "factory" | "pulse")
    this.lens = "ops";
    this.lensPinned = false;

    // Full-width tab workspace mode ("ops" | "router" | "factory" | "pulse")
    const initMode = props()?.mode;
    if (initMode === "mission") {
      this.workspaceMode = "router";
    } else if (initMode === "ops" || initMode === "router" || initMode === "factory" || initMode === "pulse") {
      this.workspaceMode = initMode;
    } else {
      this.workspaceMode = null;
    }
    const initTgt = (() => {
      try {
        return shared("termctl.workspaceTarget");
      } catch (_) {
        return null;
      }
    })();
    this.lastWorkspaceSeq = initTgt && typeof initTgt.seq === "number" ? initTgt.seq : 0;

    this.boardFilter = "all"; // "all" | "open" | "claimed" | "verify" | "needs-human" | "failed" | "done"
    this.showArchivedBoard = false;
    this.showArchivedTasks = false;
    this.showDroppedScopes = false;
    this.confirmReleaseId = null;
    this.confirmArchiveScopeId = null;
    this.confirmArchiveAllTasks = false;
    this.gcNotice = null;
    this.treeDrag = null;
    this.treeDropTarget = null;
    this.panelWidth = 0;
    this.showOtherPanes = false;
    this.stageMode = false;
    this.stageZoomedPane = null;
    this.stagePane = null;
    this.tabArrangeIdx = {};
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
    this.connErr = null;
    this.actionErr = null;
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

    // Inline board spec composer state (created once in init()).
    this.showBoardForm = false;
    this.boardPosting = false;
    this.boardRisk = "low";
    this.boardTitleText = "";
    this.boardOracleText = "";
    this.boardProjectText = "";
    this.boardPathsText = "";
    this.boardSpecText = "";

    this.boardTitleInput = InputState.new({ value: "" });
    this.boardTitleInput.on("change", (_e, cx) => {
      this.boardTitleText = this.boardTitleInput.value();
      cx.notify();
    });
    this.boardTitleInput.on("submit", (_e, cx) => this.submitBoardPost(cx));

    this.boardOracleInput = InputState.new({ value: "" });
    this.boardOracleInput.on("change", (_e, cx) => {
      this.boardOracleText = this.boardOracleInput.value();
      cx.notify();
    });
    this.boardOracleInput.on("submit", (_e, cx) => this.submitBoardPost(cx));

    this.boardProjectInput = InputState.new({ value: "" });
    this.boardProjectInput.on("change", (_e, cx) => {
      this.boardProjectText = this.boardProjectInput.value();
      cx.notify();
    });
    this.boardProjectInput.on("submit", (_e, cx) => this.submitBoardPost(cx));

    this.boardPathsInput = InputState.new({ value: "" });
    this.boardPathsInput.on("change", (_e, cx) => {
      this.boardPathsText = this.boardPathsInput.value();
      cx.notify();
    });
    this.boardPathsInput.on("submit", (_e, cx) => this.submitBoardPost(cx));

    this.boardSpecInput = InputState.new({ value: "" });
    this.boardSpecInput.on("change", (_e, cx) => {
      this.boardSpecText = this.boardSpecInput.value();
      cx.notify();
    });
    this.boardSpecInput.on("submit", (_e, cx) => this.submitBoardPost(cx));

    // Role & attach modal dialog state (initialized once in init()).
    this.roleCtx = null;
    this.roleLoading = false;
    this.roleBusy = false;
    this.roleErr = null;
    this.roleAttachSubDepth = 0;
    this.roleAttachMode = "worker";
    this.roleAttachModeUserSet = false;
    this.roleNotify = false;
    this.roleScopeName = "";
    this.roleScopeInput = InputState.new({ value: "", placeholder: "Optional scope name (blank = auto)" });
    this.roleScopeInput.on("change", (_e, cx) => {
      this.roleScopeName = this.roleScopeInput.value();
      cx.notify();
    });

    // Move-pane-to-space modal dialog state (initialized once in init()).
    this.movePlace = "tab";
    this.moveFilterText = "";
    this.moveBusy = false;
    this.moveErr = null;
    this.lastMoveReqSeq = 0;
    this.moveFilterInput = InputState.new({ value: "", placeholder: "Filter spaces (or name for new space)..." });
    this.moveFilterInput.on("change", (_e, cx) => {
      this.moveFilterText = this.moveFilterInput.value();
      cx.notify();
    });
    this.moveFilterInput.on("submit", (_e, clickCx) => {
      if (this.moveBusy || props()?.mode !== "move-space") return;
      const p = props() || {};
      const termAddr = String(p.targetPane || "").replace(/^hc:/, "");
      const place = this.movePlace || "tab";
      const top = pickTopMoveTarget(termAddr, p.targetFolder || "", place, this.moveFilterText || "");
      const query = (this.moveFilterText || "").trim();
      if (!top && !query) return;
      const req = top
        ? { seq: Date.now(), termAddr, targetSpaceId: top.space.id, place }
        : { seq: Date.now(), termAddr, targetSpaceId: "", place, createNewSpace: true, newSpaceName: query, newSpaceFolder: p.targetFolder || "" };
      const inboxAlive = (() => {
        try {
          return Boolean(shared("termctl.inboxAlive"));
        } catch (_) {
          return false;
        }
      })();
      if (inboxAlive) {
        setShared("termctl.moveRequest", req);
        if (p.overlay) closeOverlay(p.overlay);
        run("termctl-inbox.exec-move");
        return;
      }
      clickCx.spawn(async (spawnCx) => {
        this.moveBusy = true;
        spawnCx.notify();
        try {
          const ok = await movePaneToSpace(spawnCx, req);
          if (ok && p.overlay) {
            closeOverlay(p.overlay);
          }
        } finally {
          this.moveBusy = false;
          spawnCx.notify();
        }
      });
    });

    // Regroup-by-repo/folder modal state (initialized before checking() preflight).
    this.regroupScope = "all";
    this.regroupFilter = "agents";
    this.regroupAllowNew = true;
    this.regroupRoots = {};
    this.regroupLoading = false;
    this.regroupBusy = false;
    this.regroupErr = null;
    this.regroupExcluded = new Set();
    this.lastRegroupReqSeq = 0;
    this.regroupProbeSeq = 0;
    this.regroupProbedOnce = false;
    this.inboxAliveRegistered = false;

    if (checking()) return;

    if (props()?.mode === "role-picker") {
      loadRoleContext(this, cx);
      return;
    }
    if (props()?.mode === "move-space") {
      if (typeof this.moveFilterInput.focus === "function") {
        this.moveFilterInput.focus();
      }
      return;
    }
    if (props()?.mode === "regroup") {
      loadRegroupRoots(this, cx);
      return;
    }

    const aliveCount = Number(shared("termctl.inboxAliveCount") || 0) + 1;
    setShared("termctl.inboxAliveCount", aliveCount);
    setShared("termctl.inboxAlive", aliveCount > 0);
    this.inboxAliveRegistered = true;

    this.startCommandLoop(cx);
    this.startStreamLoop(cx);
  }

  isDocked() {
    const m = props()?.mode;
    return !FULL_MODES.has(m) && m !== "role-picker" && m !== "move-space" && m !== "regroup";
  }

  openRegroupDialog() {
    openOverlay({
      mod: "termctl-inbox",
      kind: "dialog",
      width: 560,
      props: { mode: "regroup" },
    });
  }

  openRolePicker(targetPane, targetFolder, targetLabel) {
    const f = this.focusedPaneContext();
    const pane = targetPane || f.focusedHc || "";
    const folder = targetFolder || (f.focusedPaneInfo && f.focusedPaneInfo.cwd) || (f.foc && f.foc.cwd) || "";
    const label = targetLabel || (f.focusedPaneInfo && (f.focusedPaneInfo.name || f.focusedPaneInfo.title)) || "";
    openOverlay({
      mod: "termctl-inbox",
      kind: "dialog",
      width: 500,
      props: {
        mode: "role-picker",
        targetPane: pane,
        targetFolder: folder,
        targetLabel: label,
      },
    });
  }

  openMoveSpacePicker(targetPane, targetFolder, targetLabel) {
    const f = this.focusedPaneContext();
    const pane = targetPane || f.focusedHc || "";
    if (!pane || !pane.startsWith("hc:")) {
      notify({ title: "Move Pane", body: "No focused Herdr terminal pane.", level: "info", timeout: 2200 });
      return;
    }
    const folder = targetFolder || (f.focusedPaneInfo && f.focusedPaneInfo.cwd) || (f.foc && f.foc.cwd) || "";
    const label = targetLabel || (f.focusedPaneInfo && (f.focusedPaneInfo.name || f.focusedPaneInfo.title)) || pane;
    openOverlay({
      mod: "termctl-inbox",
      kind: "dialog",
      width: 500,
      props: {
        mode: "move-space",
        targetPane: pane,
        targetFolder: folder,
        targetLabel: label,
      },
    });
  }

  async runPaletteRoleAction(cx, path, body, successMsg, openPickerOnAmbiguous = false) {
    try {
      if (!this.serverInfo || !this.serverInfo.url) {
        this.serverInfo = await this.ensureServer();
      }
      if (!this.serverInfo || !this.serverInfo.url) {
        notify({ title: "Termctl", body: "Local serve server is offline.", level: "warning", timeout: 2500 });
        return;
      }
      const headers = this.authHeaders({ "Content-Type": "application/json" });
      const resp = await fetch(`${this.serverInfo.url}${path}`, {
        method: "POST",
        headers,
        body: JSON.stringify(body),
      });
      const text = await resp.text();
      let data = null;
      try {
        data = text ? JSON.parse(text) : null;
      } catch (_) {}
      if (!resp.ok) {
        if (openPickerOnAmbiguous && resp.status === 409 && data && data.code === "ambiguous") {
          this.openRolePicker(body.pane, body.project || "");
          notify({ title: "Termctl", body: "Multiple coordinators match this folder — choose one.", level: "info", timeout: 2600 });
          return;
        }
        const msg = String((data && data.error) || text || `HTTP ${resp.status}`).trim();
        this.actionErr = msg;
        notify({ title: "Termctl", body: msg, level: "error", timeout: 3000 });
        cx.notify();
        return;
      }
      this.actionErr = null;
      notify({ title: "Termctl", body: successMsg(data), level: "info", timeout: 2400 });
      await this.refreshSnapshot(cx, this.needFleet());
    } catch (err) {
      const msg = String(err && err.message ? err.message : err);
      this.actionErr = msg;
      notify({ title: "Termctl", body: msg, level: "error", timeout: 3000 });
    }
    cx.notify();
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
    const miseRes = await exec(`${home()}/.local/share/mise/shims/harness-ops`, args, { timeout: 8000 });
    const miseMissing = !miseRes || miseRes.code === 127;
    const miseOld = miseRes && miseRes.code === 2 && /unknown command|unrecognized argument/i.test(miseRes.stderr || "");
    if (!miseMissing && !miseOld) return miseRes;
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
    if (this.ensuredOnce) {
      const existing = await this.readHealthyServeInfo();
      if (existing) return existing;
    }

    let res = await this.runOps(["serve", "ensure", "--json"]);
    if (!res || res.code !== 0) {
      if (res && (res.code === 2 || res.code === 127)) {
        res = await exec(`${home()}/.local/share/mise/shims/harness-ops`, ["serve", "ensure", "--json"], { timeout: 8000 });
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
      const msg = String((data && data.error) || text || `HTTP ${resp.status}`).trim();
      throw new Error(msg);
    }
    return data;
  }

  async close(_cx) {
    if (this.inboxAliveRegistered) {
      const nextCount = Math.max(0, Number(shared("termctl.inboxAliveCount") || 1) - 1);
      setShared("termctl.inboxAliveCount", nextCount);
      setShared("termctl.inboxAlive", nextCount > 0);
      this.inboxAliveRegistered = false;
    }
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

  isDescendantCoord(candidatePane, ancestorPane) {
    if (!candidatePane || !ancestorPane) return false;
    const byPane = new Map();
    for (const c of this.coordinators || []) {
      if (c && c.pane) byPane.set(c.pane, c);
    }
    const seen = new Set();
    let cur = candidatePane;
    while (cur && !seen.has(cur)) {
      seen.add(cur);
      const node = byPane.get(cur);
      if (!node || !node.parent) return false;
      if (node.parent === ancestorPane) return true;
      cur = node.parent;
    }
    return false;
  }

  commitTreeDrop(cx) {
    const drag = this.treeDrag;
    const target = this.treeDropTarget;
    this.treeDrag = null;
    this.treeDropTarget = null;
    if (!drag || !target) {
      if (drag) cx.notify();
      return;
    }
    if (target === "__root__" || target === "__root_top__" || target === "__root_bottom__") {
      if (drag.kind === "coord" && drag.currentParent) {
        this.act(cx, {
          apiPath: "/api/coordinators/toggle",
          body: { pane: drag.pane, active: true, parent: "" },
          onSuccess: () => {
            notify({ title: "Termctl", body: `Detached ${drag.name || drag.pane} to root`, level: "info", timeout: 2200 });
          },
        });
      }
      cx.notify();
      return;
    }
    if (target === drag.pane || target === drag.currentParent) {
      cx.notify();
      return;
    }
    if (drag.kind === "coord" && this.isDescendantCoord(target, drag.pane)) {
      notify({ title: "Termctl", body: "Cannot drop a coordinator under its own descendant.", level: "warning", timeout: 2400 });
      cx.notify();
      return;
    }
    const tgtCoord = (this.coordinators || []).find((c) => c && c.pane === target);
    const tgtName = tgtCoord ? this.coordDisplayName(tgtCoord) : target;
    if (drag.kind === "coord") {
      this.act(cx, {
        apiPath: "/api/coordinators/toggle",
        body: { pane: drag.pane, active: true, lead: false, parent: target },
        onSuccess: () => {
          notify({ title: "Termctl", body: `Moved ${drag.name || drag.pane} under ${tgtName}`, level: "info", timeout: 2200 });
        },
      });
    } else if (drag.kind === "scope") {
      this.act(cx, {
        apiPath: "/api/panes/attach",
        body: { pane: drag.pane, owner: target, name: drag.name || "", sub_depth: drag.subDepth || 0, force: true },
        onSuccess: () => {
          notify({ title: "Termctl", body: `Attached ${drag.name || drag.pane} under ${tgtName}`, level: "info", timeout: 2200 });
        },
      });
    }
    cx.notify();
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

  claimByPaneMap() {
    return buildClaimByPane(this.board, this.tasks, this.inbox);
  }

  activeLens() {
    if (this.lensPinned) return this.lens;
    const { focusedHc } = this.focusedPaneContext();
    return detectRecommendedLens({
      focusedHc,
      coordinators: this.coordinators,
      scopes: this.scopes,
      board: this.board,
      claimByPane: this.claimByPaneMap(),
    });
  }

  activeWorkspaceMode() {
    if (this.workspaceMode) return this.workspaceMode;
    const initMode = props()?.mode;
    if (initMode === "ops" || initMode === "router" || initMode === "factory" || initMode === "pulse") return initMode;
    if (initMode === "mission") return "router";
    return this.activeLens();
  }

  syncWorkspaceTarget(cx) {
    if (!FULL_MODES.has(props()?.mode)) return;
    try {
      const tgt = shared("termctl.workspaceTarget");
      if (tgt && typeof tgt === "object" && typeof tgt.seq === "number" && tgt.seq > this.lastWorkspaceSeq) {
        this.lastWorkspaceSeq = tgt.seq;
        const m = tgt.mode === "mission" ? "router" : tgt.mode;
        if (m === "ops" || m === "router" || m === "factory" || m === "pulse") {
          const prevMode = this.workspaceMode;
          this.workspaceMode = m;
          if (m !== prevMode && !checking()) {
            if (m === "pulse" || m === "router") {
              this.refreshPulse(cx);
            }
            if (m === "ops" || m === "router" || m === "factory") {
              this.scheduleRefresh(cx, 10);
            }
          }
        }
      }
    } catch (_) {}
  }

  setLens(cx, lens, pinned = true) {
    if (this.lens !== lens || this.lensPinned !== pinned) {
      this.trackTelemetry("herdr.tab", { ok: true, detail: `lens:${pinned ? lens : "auto"}` });
    }
    this.lens = lens;
    this.lensPinned = pinned;
    this.treeDrag = null;
    this.treeDropTarget = null;
    if (lens === "pulse") {
      this.refreshPulse(cx);
    } else if (lens === "ops" || lens === "router") {
      this.refreshSnapshot(cx, true);
    }
    if (cx && cx.notify) cx.notify();
  }

  setWorkspaceMode(cx, mode) {
    const normalized = mode === "mission" ? "router" : mode;
    this.workspaceMode = normalized;
    this.treeDrag = null;
    this.treeDropTarget = null;
    if (normalized === "pulse" || normalized === "router") {
      this.refreshPulse(cx);
    }
    if (normalized === "ops" || normalized === "router" || normalized === "factory") {
      this.refreshSnapshot(cx, true);
    }
    this.trackTelemetry("herdr.tab", { ok: true, detail: `ws:${normalized}` });
    if (cx && cx.notify) cx.notify();
  }

  openBoardForm(cx) {
    if (!this.isMissionMode()) {
      this.lens = "factory";
      this.lensPinned = true;
    }
    if (!this.boardProjectText.trim()) {
      const { foc } = this.focusedPaneContext();
      const primary = this.primaryCoordinator();
      const firstFolder = (this.mergedFleet().find((p) => p && p.folder) || {}).folder || "";
      const suggested = (foc && foc.cwd) || (primary && primary.project) || firstFolder || "";
      if (suggested) {
        this.boardProjectText = suggested;
        this.boardProjectInput.set_value(suggested);
      }
    }
    this.showBoardForm = true;
    this.boardTitleInput.focus();
    if (cx && cx.notify) cx.notify();
  }

  jumpToBoardItem(cx, boardID) {
    if (boardID) {
      this.expandedBoard.add(boardID);
      const item = this.board.find((b) => b && b.id === boardID);
      if (item && (item.status === "done" || item.status === "failed")) {
        this.showArchivedBoard = true;
      }
    }
    if (this.isMissionMode()) {
      this.setWorkspaceMode(cx, "factory");
    } else {
      this.boardFilter = "all";
      this.setLens(cx, "factory", true);
    }
  }

  focusLinkedAsk(cx, askID) {
    if (askID) this.expandedAsks.add(askID);
    if (this.isMissionMode()) {
      if (cx && cx.notify) cx.notify();
    } else {
      this.setLens(cx, "ops", true);
    }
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
    const m = props()?.mode;
    return FULL_MODES.has(m) || this.panelWidth >= 700;
  }

  isRailMode() {
    return !FULL_MODES.has(props()?.mode) && this.panelWidth > 0 && this.panelWidth < 120;
  }

  openWorkspaceTab(mode) {
    const target = mode;
    const normalized = mode === "mission" ? "router" : mode;
    const titles = {
      ops: "Ops Deck",
      router: "Router Cockpit",
      mission: "Mission Control",
      factory: "Factory Board",
      pulse: "Termctl Pulse",
    };
    this.trackTelemetry("herdr.tab", { ok: true, detail: `open:${target}` });
    try {
      const existing = findWorkspaceTab(spaces());
      if (existing) {
        setShared("termctl.workspaceTarget", { mode: normalized, seq: Date.now() });
        run("tab.rename", { id: existing.tab.id, name: titles[target] || "Router Cockpit" });
        run("space.select", { id: existing.space.id });
        run("tab.select", { id: existing.tab.id });
        return;
      }
      setShared("termctl.workspaceTarget", { mode: normalized, seq: Date.now() });
    } catch (_) {}
    run("tab.new", { name: titles[target] || "Router Cockpit", mod: "termctl-inbox", props: { mode: target } });
  }

  openMissionTab() {
    this.openWorkspaceTab("mission");
  }

  needFleet() {
    const active = this.isMissionMode() ? this.activeWorkspaceMode() : this.activeLens();
    return active === "ops" || active === "router" || active === "factory";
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
          await this.refreshSnapshot(cx, this.needFleet());
          const mode = this.isMissionMode() ? this.activeWorkspaceMode() : this.activeLens();
          if (mode === "pulse" || mode === "router") {
            await this.refreshPulse(cx);
          }
        } else if (cmd === "reconnect") {
          this.closeSSE();
          this.serverInfo = null;
          this.startStreamLoop(cx);
        } else if (cmd === "tab-inbox" || cmd === "tab-fleet" || cmd === "tab-command" || cmd === "lens-ops") {
          this.setLens(cx, "ops", true);
        } else if (cmd === "tab-board" || cmd === "lens-factory") {
          this.setLens(cx, "factory", true);
        } else if (cmd === "tab-pulse") {
          this.setLens(cx, "pulse", true);
          await this.refreshPulse(cx);
        } else if (cmd === "lens-router") {
          this.setLens(cx, "router", true);
        } else if (cmd === "lens-auto") {
          this.lensPinned = false;
          await this.refreshSnapshot(cx, true);
        } else if (cmd === "open-mission") {
          this.openMissionTab();
        } else if (cmd === "open-ops") {
          this.openWorkspaceTab("ops");
        } else if (cmd === "open-router") {
          this.openWorkspaceTab("router");
        } else if (cmd === "open-factory") {
          this.openWorkspaceTab("factory");
        } else if (cmd === "open-pulse") {
          this.openWorkspaceTab("pulse");
        } else if (cmd === "toggle-stage") {
          const { focusedHc } = this.focusedPaneContext();
          const focusedCoord = focusedHc ? this.coordinators.find((c) => c && c.pane === focusedHc) : null;
          const primary = (focusedCoord && focusedCoord.pane) || (this.primaryCoordinator() && this.primaryCoordinator().pane) || "";
          this.toggleStageMode(cx, primary);
        } else if (cmd === "role-picker") {
          this.openRolePicker();
        } else if (cmd === "move-space") {
          this.openMoveSpacePicker();
        } else if (cmd === "regroup") {
          this.openRegroupDialog();
        } else if (cmd === "exec-regroup") {
          const req = (() => {
            try {
              return shared("termctl.regroupRequest");
            } catch (_) {
              return null;
            }
          })();
          if (req && Array.isArray(req.moves) && req.seq !== this.lastRegroupReqSeq) {
            this.lastRegroupReqSeq = req.seq;
            setShared("termctl.regroupRequest", null);
            await executeRegroupPlan(cx, req.moves);
          }
        } else if (cmd === "exec-move") {
          const req = (() => {
            try {
              return shared("termctl.moveRequest");
            } catch (_) {
              return null;
            }
          })();
          if (req && req.termAddr && req.seq !== this.lastMoveReqSeq) {
            this.lastMoveReqSeq = req.seq;
            setShared("termctl.moveRequest", null);
            await movePaneToSpace(cx, req);
          }
        } else if (cmd === "move-space-next") {
          const { focusedHc } = this.focusedPaneContext();
          await movePaneRelativeSpace(cx, "next", focusedHc);
        } else if (cmd === "move-space-prev") {
          const { focusedHc } = this.focusedPaneContext();
          await movePaneRelativeSpace(cx, "prev", focusedHc);
        } else if (cmd === "move-space-new") {
          const { focusedHc, foc, focusedPaneInfo } = this.focusedPaneContext();
          if (!focusedHc) {
            notify({ title: "Move Pane", body: "No focused terminal pane.", level: "info", timeout: 2200 });
          } else {
            const folder = (focusedPaneInfo && focusedPaneInfo.cwd) || (foc && foc.cwd) || "";
            await movePaneToSpace(cx, { termAddr: focusedHc, createNewSpace: true, newSpaceFolder: folder });
          }
        } else if (cmd === "role-lead" || cmd === "role-sub-coord" || cmd === "role-coord" || cmd === "role-area-lead" || cmd === "role-off") {
          const { focusedHc, foc, focusedPaneInfo } = this.focusedPaneContext();
          if (!focusedHc) {
            notify({ title: "Termctl", body: "No focused terminal pane.", level: "info", timeout: 2200 });
          } else {
            const role = cmd.slice("role-".length);
            const folder = (focusedPaneInfo && focusedPaneInfo.cwd) || (foc && foc.cwd) || "";
            const body = { pane: focusedHc, role, project: folder };
            if (role === "area-lead") body.sub_depth = 1;
            await this.runPaletteRoleAction(
              cx,
              "/api/panes/role",
              body,
              (r) => role === "off" ? `Cleared role on ${focusedHc}` : `${focusedHc} → ${r?.role || role}`,
              role === "area-lead"
            );
          }
        } else if (cmd === "attach-folder" || cmd === "attach-lead") {
          const { focusedHc, foc, focusedPaneInfo } = this.focusedPaneContext();
          if (!focusedHc) {
            notify({ title: "Termctl", body: "No focused terminal pane.", level: "info", timeout: 2200 });
          } else {
            const to = cmd === "attach-folder" ? "same-folder" : "lead";
            const folder = (focusedPaneInfo && focusedPaneInfo.cwd) || (foc && foc.cwd) || "";
            await this.runPaletteRoleAction(
              cx,
              "/api/panes/attach",
              { pane: focusedHc, to, project: folder },
              (r) => `Attached ${focusedHc} → ${r?.owner_name || r?.owner} (${r?.scope?.name || "scope"})`,
              cmd === "attach-folder"
            );
          }
        } else if (cmd === "adopt-tab") {
          const { focusedHc, focusedPaneInfo } = this.focusedPaneContext();
          if (!focusedHc || !focusedPaneInfo || !focusedPaneInfo.tab) {
            notify({ title: "Termctl", body: "No active tab to adopt.", level: "info", timeout: 2200 });
          } else {
            const siblings = panes()
              .filter((p) => p && p.tab === focusedPaneInfo.tab && p.terminal && `hc:${p.terminal}` !== focusedHc)
              .map((p) => `hc:${p.terminal}`);
            await this.runPaletteRoleAction(
              cx,
              "/api/panes/adopt-batch",
              { owner: focusedHc, panes: siblings },
              (r) => `Adopted ${Array.isArray(r?.adopted) ? r.adopted.length : 0} pane(s) under ${focusedHc}`
            );
          }
        } else if (cmd === "toggle-auto-role") {
          const { foc, focusedPaneInfo } = this.focusedPaneContext();
          const folder = (focusedPaneInfo && focusedPaneInfo.cwd) || (foc && foc.cwd) || "";
          if (!folder) {
            notify({ title: "Termctl", body: "No folder detected for focused pane.", level: "info", timeout: 2200 });
          } else {
            await this.runPaletteRoleAction(
              cx,
              "/api/config/auto-role",
              { space: folder, toggle: true },
              (r) => `Auto-role for ${shortPath(folder)}: ${r?.value || "updated"}`
            );
          }
        } else if (cmd === "jump-parent") {
          const { focusedHc } = this.focusedPaneContext();
          const coord = focusedHc ? this.coordinators.find((c) => c && c.pane === focusedHc) : null;
          const scope = focusedHc && !coord ? this.scopes.find((s) => s && s.pane === focusedHc && s.state !== "dropped") : null;
          const parent = (coord && coord.parent) || (scope && scope.owner) || "";
          if (parent && parent.startsWith("hc:")) {
            this.focusPaneTarget(parent);
          } else {
            notify({ title: "Termctl", body: "Focused pane has no parent coordinator.", level: "info", timeout: 2200 });
          }
        } else if (cmd === "archive-settled") {
          await this.runPaletteRoleAction(
            cx,
            "/api/tasks/archive-settled",
            {},
            (r) => `Archived ${Array.isArray(r?.archived) ? r.archived.length : 0} settled task(s)`
          );
        } else if (cmd === "run-gc") {
          await this.runPaletteRoleAction(
            cx,
            "/api/state/gc",
            {},
            () => "State GC complete"
          );
        } else if (cmd === "jump-coord") {
          const primary = (this.primaryCoordinator() && this.primaryCoordinator().pane) || "";
          if (primary) this.focusPaneTarget(primary);
        } else if (cmd === "next-pending") {
          const pending = this.inbox.filter((x) => x.status === "pending");
          if (pending.length > 0) {
            const first = pending[0];
            if (first.pane && first.pane.startsWith("hc:")) {
              this.focusPaneTarget(first.pane);
            }
          }
        } else if (cmd.startsWith("arrange-")) {
          const mode = cmd.slice("arrange-".length);
          const pendingByPane = new Set();
          if (Array.isArray(this.inbox)) {
            for (const it of this.inbox) {
              if (it && it.status === "pending" && it.pane) pendingByPane.add(it.pane);
            }
          }
          await arrangeFocusedTab(cx, mode, {
            tabState: this.tabArrangeIdx,
            pendingAsksByPane: pendingByPane,
          });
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
              this.connErr = null;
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
          await this.refreshSnapshot(cx, this.needFleet() && this.isVisible());
          const mode = this.isMissionMode() ? this.activeWorkspaceMode() : this.activeLens();
          if ((mode === "pulse" || (this.isMissionMode() && mode === "router")) && this.isVisible()) {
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
        const snap = await this.apiFetch(`/api/snapshot?fleet=${includeFleet ? "1" : "0"}&board=all`);
        this.applySnapshot(snap, cx);
        this.connErr = null;
      } else {
        await this.refreshViaCLI(cx);
      }
    } catch (e) {
      this.connErr = String(e && e.message ? e.message : e);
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
    } finally {
      this.pulseLoading = false;
      if (cx && cx.notify) cx.notify();
    }
  }

  async refreshViaCLI(cx) {
    const calls = [
      this.runOps(["inbox", "ls", "--json"]),
      this.runOps(["board", "ls", "--all", "--json"]),
      this.runOps(["coordinator", "status", "--all", "--json"]),
    ];
    if (this.needFleet()) {
      calls.push(this.runOps(["ls", "--all", "--json"]));
    }
    const results = await Promise.all(calls);
    const [inRes, bdRes, coRes, flRes] = results;
    if (inRes && inRes.code === 0 && inRes.stdout) this.inbox = this.parseArray(inRes.stdout, this.inbox);
    if (bdRes && bdRes.code === 0 && bdRes.stdout) this.board = this.parseArray(bdRes.stdout, this.board);
    if (coRes && coRes.code === 0 && coRes.stdout) this.coordinators = this.parseArray(coRes.stdout, this.coordinators);
    if (flRes && flRes.code === 0 && flRes.stdout) this.fleet = this.parseArray(flRes.stdout, this.fleet);
    const failed = results.find((r) => r && r.code !== 0);
    this.connErr = failed ? (failed.stderr || "harness-ops error") : null;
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
    if (this.confirmArchiveScopeId && !this.scopes.some((s) => s && s.id === this.confirmArchiveScopeId)) {
      this.confirmArchiveScopeId = null;
    }
    if (this.tasks.length === 0) {
      this.confirmArchiveAllTasks = false;
    }
    if (this.stageMode && this.coordinators.length === 0) {
      this.exitStageLayout();
    }
    if (snap.channels && typeof snap.channels === "object") this.channels = snap.channels;
    this.afterDataUpdated(cx);
  }

  afterDataUpdated(cx) {
    const pending = this.inbox.filter((x) => x.status === "pending");
    if (this.isDocked()) {
      setBadge(pending.length > 0 ? String(pending.length) : null);
      this.publishSharedState();
    }

    const activeDlgKeys = new Set();
    for (const item of pending) {
      if (item.source === "dialog" && item.dialog && item.dialog.target && item.dialog.fingerprint) {
        activeDlgKeys.add(`${item.dialog.target}:${item.dialog.fingerprint}`);
      }
    }
    for (const k of Object.keys(this.dialogCache)) {
      if (!activeDlgKeys.has(k)) delete this.dialogCache[k];
    }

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

    if (this.isDocked() && this.initialized) {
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
    if (!this.isDocked()) return;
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
      if (s && s.pane && s.state === "active") {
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
      if (tk.pane && tk.status !== "done" && tk.status !== "lost") {
        taskByPane[tk.pane] = { id: tk.id, title: tk.title || "", status: tk.status || "", owner: tk.owner || "" };
      }
    }
    const totalPending = this.inbox.filter((x) => x.status === "pending").length;
    for (const s of this.scopes) {
      if (s && s.state === "active" && s.has_dialog && !s.pane) blockedCount++;
    }
    const claimByPane = buildClaimByPane(this.board, this.tasks, this.inbox);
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
      claimByPane,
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

  async runAct(cx, { apiPath, method = "POST", body = null, cliFallback = null, onSuccess = null }) {
    let ok = false;
    let payload = null;
    let stdout = "";
    try {
      if (this.serverInfo && this.serverInfo.url && apiPath) {
        payload = await this.apiFetch(apiPath, {
          method,
          body: body ? JSON.stringify(body) : undefined,
        });
        this.actionErr = null;
        ok = true;
      } else if (cliFallback) {
        const res = await this.runOps(cliFallback);
        if (res.code !== 0) {
          this.actionErr = res.stderr || res.stdout || `exit ${res.code}`;
        } else {
          stdout = (res.stdout || "").trim();
          this.actionErr = null;
          ok = true;
        }
      } else {
        this.actionErr = "Offline: local SSE server required for this action.";
      }
    } catch (e) {
      this.actionErr = String(e && e.message ? e.message : e);
      this.trackTelemetry("herdr.action_error", { cmd: apiPath || (cliFallback && cliFallback[0]) || "act", ok: false });
    }
    if (ok && typeof onSuccess === "function") {
      try {
        onSuccess(payload, stdout);
      } catch (_) {
        // Ignore callback formatting errors so snapshot refresh still runs.
      }
    }
    await this.refreshSnapshot(cx, this.needFleet());
    return ok;
  }

  runGC(cx) {
    this.confirmArchiveScopeId = null;
    this.confirmArchiveAllTasks = false;
    this.act(cx, {
      apiPath: "/api/state/gc",
      body: {},
      cliFallback: ["state", "gc"],
      onSuccess: (data, stdout) => {
        if (data && typeof data === "object") {
          const lost = (data.pruned_leases || 0) + (data.pruned_jobs || 0) + (data.pruned_coordinators || 0);
          const archived = (data.archived_jobs || 0) + (data.archived_scopes || 0);
          const purged =
            (data.purged_jobs || 0) +
            (data.purged_leases || 0) +
            (data.purged_scopes || 0) +
            (data.purged_board || 0) +
            (data.purged_inbox || 0);
          const parts = [];
          if (lost > 0) parts.push(`${lost} lost`);
          if (archived > 0) parts.push(`${archived} archived`);
          if (purged > 0) parts.push(`${purged} purged`);
          this.gcNotice = parts.length > 0 ? `GC: ${parts.join(", ")}` : "GC: nothing stale to clean";
        } else {
          this.gcNotice = stdout || "GC finished";
        }
      },
    });
  }

  act(cx, opts) {
    cx.spawn(async (cx) => {
      await this.runAct(cx, opts);
    });
  }

  submitReply(cx) {
    const id = this.replyTarget;
    const text = (this.replyText || "").trim();
    if (!id || !text) return;
    cx.spawn(async (cx) => {
      const ok = await this.runAct(cx, {
        apiPath: `/api/inbox/${encodeURIComponent(id)}/reply`,
        body: { text },
        cliFallback: ["inbox", "reply", id, "--text", text, "--by", "herdr"],
      });
      if (ok) {
        this.replyTarget = null;
        this.replyText = "";
        this.replyInput.set_value("");
        cx.notify();
      }
    });
  }

  submitBoardPost(cx) {
    if (this.boardPosting) return;
    const title = (this.boardTitleText || "").trim();
    const oracle = (this.boardOracleText || "").trim();
    const project = (this.boardProjectText || "").trim();
    if (!title || !oracle || !project) {
      this.actionErr = "Spec requires title, oracle command, and project folder.";
      cx.notify();
      return;
    }
    const paths = (this.boardPathsText || "")
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    const spec = (this.boardSpecText || "").trim();
    const risk = this.boardRisk || "low";

    const cliArgs = ["board", "post", "--title", title, "--oracle", oracle, "--risk", risk, "--project", project];
    if (paths.length > 0) cliArgs.push("--paths", paths.join(","));
    if (spec) cliArgs.push("--spec", spec);

    this.boardPosting = true;
    cx.notify();
    cx.spawn(async (cx) => {
      try {
        const ok = await this.runAct(cx, {
          apiPath: "/api/board",
          body: { title, oracle, paths, risk, spec, project },
          cliFallback: cliArgs,
        });
        if (ok) {
          this.boardTitleText = "";
          this.boardOracleText = "";
          this.boardPathsText = "";
          this.boardSpecText = "";
          this.boardRisk = "low";
          this.boardTitleInput.set_value("");
          this.boardOracleInput.set_value("");
          this.boardPathsInput.set_value("");
          this.boardSpecInput.set_value("");
          this.showBoardForm = false;
        }
      } finally {
        this.boardPosting = false;
        cx.notify();
      }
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
        this.sendText = "";
        this.sendInput.set_value("");
        this.actionErr = null;
        this.openPanePreview(cx, fp);
      } catch (e) {
        this.actionErr = String(e.message || e);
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

  mergedFleet() {
    const byId = {};
    for (const fp of this.fleet) {
      if (fp && fp.id) byId[fp.id] = { ...fp };
    }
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

  renderLensTabs(t, cx) {
    const active = this.activeLens();
    const counts = boardStatusCounts(this.board);
    const items = [
      { id: "ops", label: "Ops", count: 0 },
      { id: "router", label: "Router", count: this.coordinators.length },
      { id: "factory", label: "Factory", count: counts.active },
      { id: "pulse", label: "Pulse", count: 0 },
    ];
    return h_flex()
      .gap(2)
      .items_center()
      .children(
        items.map((item) => {
          const isAct = active === item.id;
          const accent = lensColor(item.id, t);
          return h_flex()
            .id(`lens-${item.id}`)
            .h(24)
            .px(5)
            .gap(3)
            .flex_none()
            .items_center()
            .rounded(6)
            .when(isAct, (el) => el.bg(t.raised).border_1().border_color(accent))
            .text_color(isAct ? t.foreground : t.dim)
            .text_size(11)
            .font_medium()
            .cursor_pointer()
            .on_click((_e, cx) => this.setLens(cx, item.id, true))
            .child(item.label)
            .when(item.count > 0, (el) =>
              el.child(
                div()
                  .px(4)
                  .rounded(4)
                  .bg(t.background)
                  .text_size(9.5)
                  .text_color(isAct ? accent : t.dim)
                  .child(String(item.count))
              )
            );
        })
      )
      .when(this.lensPinned, (el) =>
        el.child(
          div()
            .id("lens-auto")
            .size(24)
            .flex()
            .flex_none()
            .items_center()
            .justify_center()
            .rounded(4)
            .text_size(11)
            .text_color(t.dim)
            .cursor_pointer()
            .hover((s) => s.text_color(t.foreground).bg(t.raised))
            .tooltip("Return to Auto lens")
            .on_click((_e, cx) => {
              this.lensPinned = false;
              cx.notify();
            })
            .child("↺")
        )
      );
  }

  renderWorkspaceSwitcher(t, cx) {
    const active = this.activeWorkspaceMode();
    const counts = boardStatusCounts(this.board);
    const tabs = [
      { id: "ops", label: "Ops Deck" },
      { id: "router", label: "★ Router Cockpit" },
      { id: "factory", label: counts.active > 0 ? `Factory Board (${counts.active})` : "Factory Board" },
      { id: "pulse", label: "Pulse" },
    ];
    return h_flex()
      .gap(6)
      .items_center()
      .children(
        tabs.map((tab) => {
          const isAct = active === tab.id;
          const accent = lensColor(tab.id, t);
          return h_flex()
            .id(`ws-tab-${tab.id}`)
            .h(28)
            .px(10)
            .items_center()
            .rounded(6)
            .when(isAct, (el) => el.bg(t.raised).border_1().border_color(accent))
            .text_color(isAct ? t.foreground : t.dim)
            .text_size(11.5)
            .font_semibold()
            .cursor_pointer()
            .on_click((_e, cx) => this.setWorkspaceMode(cx, tab.id))
            .child(tab.label);
        })
      );
  }

  renderRail(t, dotColor) {
    const pendingCount = this.inbox.filter((x) => x.status === "pending").length;
    const boardCounts = boardStatusCounts(this.board);
    const active = this.activeLens();
    const accent = lensColor(active, t);
    return v_flex()
      .id("termctl-rail")
      .size_full()
      .py(10)
      .gap(10)
      .items_center()
      .bg(t.background)
      .cursor_pointer()
      .on_click(() => this.openWorkspaceTab(active))
      .child(div().size(9).rounded(5).bg(accent))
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
      .when(boardCounts.active > 0, (el) =>
        el.child(
          div()
            .px(5)
            .py(2)
            .rounded(6)
            .bg(t.raised)
            .text_size(9.5)
            .font_semibold()
            .text_color(t.done || t.ansi6 || t.accent)
            .child(`B${boardCounts.active}`)
        )
      )
      .child(div().text_size(9.5).text_color(t.dim).child(String(this.scopes.filter((s) => s && s.state !== "dropped").length || this.mergedFleet().length)))
      .child(div().flex_1())
      .child(div().size(6).rounded(3).bg(dotColor));
  }

  render(cx) {
    if (props()?.mode === "role-picker") {
      return renderRoleDialog(this, theme(), cx);
    }
    if (props()?.mode === "move-space") {
      return renderMoveSpaceDialog(this, theme(), cx);
    }
    if (props()?.mode === "regroup") {
      return renderRegroupDialog(this, theme(), cx);
    }
    this.syncWorkspaceTarget(cx);
    if (!checking() && this.pausedByHidden && this.isVisible()) {
      this.startStreamLoop(cx);
    }
    const t = theme();
    const banner = renderChannelBanner(this, t);
    const errorBanners = renderErrorBanners(this, t);
    const dotColor = this.sseConnected ? (t.done || t.accent) : this.streamMode === "watch" ? (t.yellow || t.working || t.dim) : t.dim;
    const statusLabel = this.sseConnected ? "SSE live" : this.streamMode === "watch" ? "watch fallback" : "offline";
    const isRail = this.isRailMode();
    const isFull = this.isMissionMode();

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

    const activeSidebarLens = this.activeLens();
    const activeWs = this.activeWorkspaceMode();

    return v_flex()
      .id("termctl-inbox-root")
      .size_full()
      .min_h(0)
      .p(10)
      .gap(8)
      .bg(t.background)
      .text_color(t.foreground)
      .on_window_mouse_up("left", (_e, cx) => {
        if (this.treeDrag) {
          this.commitTreeDrop(cx);
        }
      })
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
          .gap(4)
          .child(
            div().flex_1().min_w(0).child(
              isFull ? this.renderWorkspaceSwitcher(t, cx) : this.renderLensTabs(t, cx)
            )
          )
          .child(
            h_flex()
              .id("sse-pill")
              .flex_none()
              .gap(4)
              .px(isFull ? 7 : 5)
              .h(22)
              .items_center()
              .rounded(4)
              .bg(t.raised)
              .text_size(10)
              .text_color(t.muted)
              .tooltip(`${statusLabel} (click to reconnect)`)
              .cursor_pointer()
              .on_click((_e, cx) => {
                this.closeSSE();
                this.serverInfo = null;
                this.startStreamLoop(cx);
              })
              .child(div().size(6).rounded(3).bg(dotColor))
              .when(isFull, (el) => el.child(statusLabel))
          )
          .child(
            (isFull
              ? btn(t, "regroup-btn", "Regroup", false, () => this.openRegroupDialog())
              : btn(t, "regroup-btn", "⇄", false, () => this.openRegroupDialog()).w(24).px(0).justify_center()
            ).tooltip("Regroup panes by repo / folder")
          )
          .child(
            (isFull
              ? btn(t, "refresh-btn", this.loading ? "…" : "Refresh", false, (cx) => {
                  this.dialogCache = {};
                  this.refreshSnapshot(cx, this.needFleet());
                  if (activeSidebarLens === "pulse" || activeWs === "pulse" || (isFull && activeWs === "router")) {
                    this.refreshPulse(cx);
                  }
                })
              : btn(t, "refresh-btn", this.loading ? "…" : "↻", false, (cx) => {
                  this.dialogCache = {};
                  this.refreshSnapshot(cx, this.needFleet());
                  if (activeSidebarLens === "pulse" || activeWs === "pulse" || (isFull && activeWs === "router")) {
                    this.refreshPulse(cx);
                  }
                }).w(24).px(0).justify_center()
            ).tooltip("Refresh")
          )
          .when(!isFull, (el) =>
            el.child(
              btn(t, "expand-ws-btn", "↗", false, () => this.openWorkspaceTab(activeSidebarLens)).w(24).px(0).justify_center().tooltip("Open full workspace tab")
            )
          )
      )
      .when(Boolean(banner), (el) => el.child(banner))
      .when(Boolean(errorBanners), (el) => el.child(errorBanners))
      .when(isFull, (el) => el.child(renderFullWorkspace(this, t, cx)))
      .when(!isFull, (el) =>
        el.child(
          div()
            .id("termctl-sidebar-scroll")
            .flex_1()
            .min_h(0)
            .overflow_y_scrollbar()
            .child(
              v_flex()
                .gap(8)
                .child(renderAttentionStrip(this, t, cx, { idPrefix: "sb-a-" }))
                .when(activeSidebarLens !== "pulse" && activeSidebarLens !== "router", (e2) =>
                  e2.child(renderFocusedContextCard(this, t, cx, { idPrefix: "sb-fc-" }))
                )
                .child(
                  activeSidebarLens === "ops"
                    ? renderOpsSidebar(this, t, cx)
                    : activeSidebarLens === "router"
                    ? renderRouterSidebar(this, t, cx)
                    : activeSidebarLens === "factory"
                    ? renderFactorySidebar(this, t, cx)
                    : renderPulse(this, t, cx)
                )
            )
        )
      );
  }
}
