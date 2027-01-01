import { panes, focused, agents, run, notify } from "herdr";

export const ARRANGE_CYCLE = ["main-left", "main-top", "tiled", "focus-left"];

const LAYOUT_LABELS = {
  "main-left": "Main Left (45/55)",
  "main-top": "Main Top",
  tiled: "Tiled Grid",
  "focus-left": "Focus Left (70/30)",
  columns: "Columns",
  rows: "Rows",
  prioritize: "Prioritize Active/Blocked",
};

let arranging = false;

function sleepMs(cx, ms) {
  if (cx && typeof cx.sleep === "function") {
    return cx.sleep(ms);
  }
  return Promise.resolve();
}

function terminalPanesInTab(tabId) {
  return panes().filter((p) => p && p.tab === tabId && p.terminal);
}

function urgencyScore(p, focusedPaneId, pendingByPane, agentByTerm) {
  if (pendingByPane && (pendingByPane.has(p.pane) || (p.terminal && (pendingByPane.has(p.terminal) || pendingByPane.has("hc:" + p.terminal))))) {
    return 4;
  }
  const ag = agentByTerm ? agentByTerm.get(p.terminal) : null;
  const status = (ag && ag.status) || p.status || null;
  if (status === "blocked") return 3;
  if (status === "done") return 2;
  if (status === "working") return 1;
  if (status === "idle") return 0;
  if (p.pane === focusedPaneId) return -0.5;
  return -1;
}

async function waitUntil(cx, predicate, timeoutMs = 3000, stepMs = 50) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    if (predicate()) return true;
    await sleepMs(cx, stepMs);
  }
  return predicate();
}

function paneForTerminal(termAddr) {
  return panes().find((p) => p && p.terminal === termAddr) || null;
}

function buildRowsPartition(ordered) {
  const n = ordered.length;
  const cols = Math.ceil(Math.sqrt(n));
  const rowCount = Math.ceil(n / cols);
  const rows = [];
  let idx = 0;
  for (let r = 0; r < rowCount; r++) {
    const remaining = n - idx;
    const rowsLeft = rowCount - r;
    const size = Math.ceil(remaining / rowsLeft);
    rows.push(ordered.slice(idx, idx + size));
    idx += size;
  }
  return rows;
}

export async function arrangeFocusedTab(cx, mode, opts = {}) {
  if (arranging) return;
  arranging = true;

  let mainTerm = "";
  const parked = new Set();

  try {
    const f = focused();
    if (!f || !f.tab) {
      notify({ title: "Arrange Tab", body: "No active tab to arrange.", level: "info", timeout: 2200 });
      return;
    }
    const tabId = f.tab;
    let tabPanes = terminalPanesInTab(tabId);
    if (tabPanes.length <= 1) {
      notify({ title: "Arrange Tab", body: "Nothing to arrange (1 terminal pane).", level: "info", timeout: 2200 });
      return;
    }

    const zoomed = tabPanes.find((p) => p.zoomed);
    if (zoomed) {
      run("pane.zoom", { pane: zoomed.pane });
      await sleepMs(cx, 80);
      tabPanes = terminalPanesInTab(tabId);
    }

    const tabState = opts.tabState || {};
    let layoutName = mode;
    let mainPane = null;
    let others = [];

    if (mode === "cycle") {
      const prev = typeof tabState[tabId] === "number" ? tabState[tabId] : -1;
      const next = (prev + 1) % ARRANGE_CYCLE.length;
      tabState[tabId] = next;
      layoutName = ARRANGE_CYCLE[next];
    } else if (ARRANGE_CYCLE.includes(mode)) {
      tabState[tabId] = ARRANGE_CYCLE.indexOf(mode);
    }

    if (mode === "prioritize") {
      const pendingByPane = opts.pendingAsksByPane || null;
      const agentByTerm = new Map();
      const liveAgents = Array.isArray(opts.agentsList) && opts.agentsList.length > 0 ? opts.agentsList : agents();
      if (Array.isArray(liveAgents)) {
        for (const a of liveAgents) {
          if (a && a.address) agentByTerm.set(a.address, a);
        }
      }
      const indexed = tabPanes.map((p, idx) => ({
        p,
        idx,
        score: urgencyScore(p, f.pane, pendingByPane, agentByTerm),
      }));
      indexed.sort((a, b) => {
        if (b.score !== a.score) return b.score - a.score;
        const af = a.p.pane === f.pane ? 1 : 0;
        const bf = b.p.pane === f.pane ? 1 : 0;
        if (bf !== af) return bf - af;
        return a.idx - b.idx;
      });
      mainPane = indexed[0].p;
      others = indexed.slice(1).map((x) => x.p);
      layoutName = typeof tabState[tabId] === "number" ? ARRANGE_CYCLE[tabState[tabId]] : "main-left";
    } else {
      mainPane = tabPanes.find((p) => p.pane === f.pane) || tabPanes[0];
      others = tabPanes.filter((p) => p.pane !== mainPane.pane);
    }

    mainTerm = mainPane.terminal;
    const otherTerms = others.map((p) => p.terminal).filter(Boolean);
    if (!mainTerm || otherTerms.length === 0) return;

    // 1. Park every non-main terminal so the tab stays open on mainTerm.
    for (const termAddr of otherTerms) {
      parked.add(termAddr);
      run("terminal.park", { terminal: termAddr });
    }
    const allParked = await waitUntil(cx, () => {
      const cur = new Set(terminalPanesInTab(tabId).map((p) => p.terminal));
      return otherTerms.every((t) => !cur.has(t));
    }, 3000, 50);
    if (!allParked) {
      notify({ title: "Arrange Tab", body: "Timed out waiting for panes to park.", level: "warning", timeout: 2500 });
      return;
    }

    const keepNext = async (anchorTerm, targetTerm, place) => {
      run("pane.focus", { terminal: anchorTerm });
      run("terminal.keep", { terminal: targetTerm, place });
      const appeared = await waitUntil(cx, () => Boolean(paneForTerminal(targetTerm)), 3000, 50);
      if (appeared) {
        parked.delete(targetTerm);
      }
      return appeared;
    };

    const ordered = [mainTerm, ...otherTerms];

    // 2. Rebuild split tree cleanly.
    if (layoutName === "main-left" || layoutName === "focus-left") {
      await keepNext(mainTerm, otherTerms[0], "right");
      for (let i = 1; i < otherTerms.length; i++) {
        await keepNext(otherTerms[i - 1], otherTerms[i], "down");
      }
      await sleepMs(cx, 60);
      const mp = paneForTerminal(mainTerm);
      if (mp) {
        if (layoutName === "focus-left") {
          run("pane.resize", { direction: "right", pane: mp.pane, px: 220 });
        } else {
          run("pane.resize", { direction: "left", pane: mp.pane, px: 60 });
        }
      }
    } else if (layoutName === "main-top") {
      await keepNext(mainTerm, otherTerms[0], "down");
      for (let i = 1; i < otherTerms.length; i++) {
        await keepNext(otherTerms[i - 1], otherTerms[i], "right");
      }
    } else if (layoutName === "tiled") {
      const rows = buildRowsPartition(ordered);
      // Place row heads top-to-bottom first.
      for (let r = 1; r < rows.length; r++) {
        await keepNext(rows[r - 1][0], rows[r][0], "down");
      }
      // Fill each row left-to-right.
      for (let r = 0; r < rows.length; r++) {
        for (let c = 1; c < rows[r].length; c++) {
          await keepNext(rows[r][c - 1], rows[r][c], "right");
        }
      }
    } else if (layoutName === "columns") {
      for (let i = 1; i < ordered.length; i++) {
        await keepNext(ordered[i - 1], ordered[i], "right");
      }
    } else if (layoutName === "rows") {
      for (let i = 1; i < ordered.length; i++) {
        await keepNext(ordered[i - 1], ordered[i], "down");
      }
    } else {
      await keepNext(mainTerm, otherTerms[0], "right");
      for (let i = 1; i < otherTerms.length; i++) {
        await keepNext(otherTerms[i - 1], otherTerms[i], "down");
      }
    }

    run("pane.focus", { terminal: mainTerm });
    const label = mode === "prioritize" ? LAYOUT_LABELS.prioritize : (LAYOUT_LABELS[layoutName] || layoutName);
    notify({ title: "Arranged tab: " + label, body: ordered.length + " panes", level: "info", timeout: 2200 });
  } catch (err) {
    notify({ title: "Arrange Tab failed", body: String(err), level: "error", timeout: 3500 });
  } finally {
    // Recovery guard: never leave any parked terminal stranded.
    if (mainTerm && parked.size > 0) {
      for (const termAddr of Array.from(parked)) {
        if (!paneForTerminal(termAddr)) {
          try {
            run("pane.focus", { terminal: mainTerm });
            run("terminal.keep", { terminal: termAddr, place: "right" });
          } catch (_) {}
        }
      }
    }
    arranging = false;
  }
}
