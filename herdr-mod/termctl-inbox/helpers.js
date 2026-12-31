import { div } from "gpui-kit";
import { h_flex } from "gpui-base";
import { home, terminalRows } from "herdr";

export const WORKSPACE_TAB_NAMES = new Set([
  "Ops Deck",
  "Router Cockpit",
  "Mission Control",
  "Factory Board",
  "Termctl Pulse",
]);

export function withAlpha(color, alphaHex, fallback) {
  if (typeof color === "string" && color.startsWith("#")) {
    if (color.length === 7) return color + alphaHex;
    if (color.length === 9) return color.slice(0, 7) + alphaHex;
  }
  return fallback;
}

export function shortPath(p) {
  if (!p) return "";
  const h = home();
  return p === h ? "~" : p.startsWith(h + "/") ? "~" + p.slice(h.length) : p;
}

export function isHttpUrl(p) {
  return typeof p === "string" && /^https?:\/\//i.test(p.trim());
}

export function resolveArtifactPath(artifact, project) {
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

export function riskColors(risk, t) {
  if (risk === "high") return { bg: t.red || t.blocked || t.accent, fg: t.solid_foreground || t.foreground };
  if (risk === "medium") return { bg: t.yellow || t.working || t.accent, fg: t.background };
  return { bg: t.raised, fg: t.muted };
}

export function ttlText(claim) {
  if (!claim || !claim.expires_at) return "";
  const left = Math.round(claim.expires_at - Date.now() / 1000);
  if (left <= 0) return "expired";
  if (left < 60) return `${left}s`;
  return `${Math.round(left / 60)}m`;
}

export function ttlUrgency(claim) {
  if (!claim || !claim.expires_at) return "";
  const left = Math.round(claim.expires_at - Date.now() / 1000);
  if (left <= 0) return "expired";
  if (left < 300) return "urgent";
  return "ok";
}

export function readLocalTerminalTail(paneID, maxLines = 24) {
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

export function btn(t, id, label, primaryOrTone, onClick, disabled = false) {
  const tone = primaryOrTone === true ? "primary" : primaryOrTone === "danger" ? "danger" : "default";
  const dangerColor = t.red || t.blocked || t.accent;
  const bg = disabled
    ? t.background
    : tone === "primary"
    ? (t.solid || t.accent)
    : tone === "danger"
    ? dangerColor
    : t.raised;
  const border = disabled
    ? t.border
    : tone === "primary"
    ? (t.solid || t.accent)
    : tone === "danger"
    ? dangerColor
    : t.input;
  const fg = disabled
    ? t.dim
    : tone === "primary" || tone === "danger"
    ? (t.solid_foreground || t.foreground)
    : t.foreground;

  return h_flex()
    .id(id)
    .h(24)
    .px(8)
    .flex_none()
    .items_center()
    .rounded(5)
    .border_1()
    .border_color(border)
    .bg(bg)
    .text_color(fg)
    .text_size(11)
    .font_medium()
    .when(!disabled, (el) => el.cursor_pointer().hover((s) => s.opacity(0.86)))
    .on_click((_e, cx) => {
      cx.stop_propagation();
      if (!disabled) onClick(cx);
    })
    .child(label);
}

export function pill(id, text, textColor, bgColor, textSize = 10, semibold = false) {
  return div()
    .id(id)
    .flex_none()
    .h(18)
    .px(semibold ? 7 : 6)
    .flex()
    .items_center()
    .rounded(5)
    .bg(bgColor)
    .text_size(textSize)
    .when(semibold, (el) => el.font_semibold())
    .when(!semibold, (el) => el.font_medium())
    .text_color(textColor)
    .child(text);
}

export function claimRecordFor(item) {
  if (!item) return null;
  if (item.claim) return item.claim;
  if (item.status !== "open" && item.last_claim) return item.last_claim;
  return null;
}

export function resolveClaimPane(item, taskPaneById, inbox) {
  if (!item) return "";
  const cl = claimRecordFor(item);
  if (cl) {
    const owner = cl.owner || "";
    if (owner && owner.startsWith("hc:")) return owner;
    if (cl.task_id && taskPaneById && taskPaneById[cl.task_id]) return taskPaneById[cl.task_id];
    if (owner && taskPaneById && taskPaneById[owner]) return taskPaneById[owner];
  }
  if (item.ask_id && Array.isArray(inbox)) {
    const askItem = inbox.find((x) => x && x.id === item.ask_id);
    if (askItem && askItem.pane && askItem.pane.startsWith("hc:")) return askItem.pane;
  }
  return "";
}

export function buildClaimByPane(board, tasks, inbox) {
  const taskPaneById = {};
  if (Array.isArray(tasks)) {
    for (const tk of tasks) {
      if (tk && tk.id && tk.pane) {
        taskPaneById[tk.id] = tk.pane;
      }
    }
  }
  const byPane = {};
  const countsByPane = {};
  if (!Array.isArray(board)) return byPane;

  const prio = (st) => (st === "needs-human" ? 4 : st === "failed" ? 3 : st === "verify" ? 2 : 1);
  const expOrInf = (entry) => (entry && entry.liveClaim && entry.expires_at > 0 ? entry.expires_at : Number.POSITIVE_INFINITY);

  for (const b of board) {
    if (!b || b.status === "done" || b.status === "open") continue;
    const cl = claimRecordFor(b);
    if (!cl && !b.ask_id) continue;
    const pane = resolveClaimPane(b, taskPaneById, inbox);
    if (!pane) continue;

    countsByPane[pane] = (countsByPane[pane] || 0) + 1;
    const liveClaim = Boolean(b.claim);
    const candidate = {
      id: b.id,
      title: b.title || "",
      status: b.status || "claimed",
      risk: b.risk || "low",
      oracle: b.oracle || "",
      liveClaim,
      expires_at: liveClaim && b.claim.expires_at ? b.claim.expires_at : 0,
      paths: Array.isArray(b.paths) && b.paths.length > 0 ? b.paths : (cl && Array.isArray(cl.paths) ? cl.paths : []),
      ask_id: b.ask_id || "",
      task_id: (cl && cl.task_id) || "",
      owner: (cl && cl.owner) || "",
      owner_name: (cl && cl.owner_name) || "",
      extraCount: 0,
    };

    const existing = byPane[pane];
    if (!existing) {
      byPane[pane] = candidate;
      continue;
    }
    const pNew = prio(candidate.status);
    const pOld = prio(existing.status);
    if (pNew > pOld) {
      byPane[pane] = candidate;
    } else if (pNew === pOld && expOrInf(candidate) < expOrInf(existing)) {
      byPane[pane] = candidate;
    }
  }

  for (const pane of Object.keys(byPane)) {
    byPane[pane].extraCount = Math.max(0, (countsByPane[pane] || 1) - 1);
  }
  return byPane;
}

export function isTaskSettled(tk) {
  return Boolean(tk && !tk.has_dialog && (tk.status === "done" || tk.status === "lost"));
}

export function isTaskTerminal(tk) {
  return Boolean(
    tk &&
      !tk.has_dialog &&
      (tk.status === "done" || tk.status === "lost" || tk.status === "exited" || tk.status === "failed")
  );
}

const GENERIC_PANE_TITLES = new Set(["default", "zsh", "bash", "sh", "fish", "shell", "terminal"]);

export function paneDisplayTitle(fp) {
  if (!fp) return "pane";
  const label = (fp.label || "").trim();
  if (label) return label;
  const title = (fp.title || "").trim();
  const harness = (fp.harness || "").trim().toLowerCase();
  if (title && !GENERIC_PANE_TITLES.has(title.toLowerCase()) && title.toLowerCase() !== harness) {
    return title;
  }
  if (fp.folder) {
    const base = shortPath(fp.folder).replace(/\/+$/, "").split("/").pop();
    if (base && base !== "~") return base;
  }
  return title || fp.harness || shortPaneId(fp.id);
}

export function shortPaneId(id) {
  if (!id || typeof id !== "string") return "";
  if (id.startsWith("iterm2:")) {
    const rest = id.slice(7);
    if (rest.length > 12) return `iterm2:${rest.slice(0, 8)}`;
  }
  return id;
}

export function shortAge(epochSec) {
  if (!epochSec || typeof epochSec !== "number" || epochSec <= 0) return "";
  const secs = Math.max(0, Math.round(Date.now() / 1000 - epochSec));
  if (secs < 60) return "now";
  if (secs < 3600) return `${Math.floor(secs / 60)}m`;
  if (secs < 86400) return `${Math.floor(secs / 3600)}h`;
  const days = Math.floor(secs / 86400);
  if (days < 14) return `${days}d`;
  if (days < 60) return `${Math.floor(days / 7)}w`;
  return `${Math.floor(days / 30)}mo`;
}

export function shortPaneStatus(status) {
  const raw = typeof status === "string" ? status.trim() : "";
  if (!raw) return { badge: "idle", detail: "" };
  const colonIdx = raw.indexOf(":");
  if (colonIdx > 0) {
    const head = raw.slice(0, colonIdx).trim();
    const rest = raw.slice(colonIdx + 1).trim();
    if (head && head.length <= 14 && !/\s/.test(head)) {
      return { badge: head, detail: rest };
    }
  }
  const spaceIdx = raw.search(/\s/);
  if (spaceIdx > 0 && raw.length > 14) {
    const head = raw.slice(0, spaceIdx).replace(/:$/, "").trim();
    const rest = raw.slice(spaceIdx + 1).trim();
    if (head && head.length <= 14) {
      return { badge: head, detail: rest };
    }
  }
  if (raw.length > 14) {
    return { badge: raw.slice(0, 12), detail: raw };
  }
  return { badge: raw, detail: "" };
}

export function partitionScopeTasks(scopes, tasks) {
  const allScopes = Array.isArray(scopes) ? scopes.filter(Boolean) : [];
  const allTasks = Array.isArray(tasks) ? tasks.filter(Boolean) : [];
  const activeScopes = [];
  const droppedScopes = [];
  const tasksByScopeId = {};
  const assignedTaskIds = new Set();
  const archivedTasks = [];

  for (const s of allScopes) {
    if (s.state === "active") activeScopes.push(s);
    else droppedScopes.push(s);
    tasksByScopeId[s.id] = [];
  }

  for (const tk of allTasks) {
    if (isTaskSettled(tk)) {
      archivedTasks.push(tk);
      if (tk.id) assignedTaskIds.add(tk.id);
      continue;
    }
    let matched = false;
    for (const s of allScopes) {
      if (tk.scope === s.id || (s.pane && tk.owner === s.pane)) {
        tasksByScopeId[s.id].push(tk);
        matched = true;
      }
    }
    if (matched && tk.id) assignedTaskIds.add(tk.id);
  }

  archivedTasks.sort((a, b) => {
    const ta = a.ended || a.started || 0;
    const tb = b.ended || b.started || 0;
    if (tb !== ta) return tb - ta;
    return (a.id || "").localeCompare(b.id || "");
  });

  const orphanTasks = allTasks.filter((tk) => !isTaskSettled(tk) && (!tk.id || !assignedTaskIds.has(tk.id)));
  return { activeScopes, droppedScopes, tasksByScopeId, orphanTasks, archivedTasks };
}

export function boardStatusCounts(board) {
  const counts = {
    total: 0,
    open: 0,
    claimed: 0,
    verify: 0,
    needsHuman: 0,
    failed: 0,
    done: 0,
    active: 0,
  };
  if (!Array.isArray(board)) return counts;
  counts.total = board.length;
  for (const b of board) {
    if (!b) continue;
    switch (b.status) {
      case "open":
        counts.open++;
        break;
      case "claimed":
        counts.claimed++;
        break;
      case "verify":
        counts.verify++;
        break;
      case "needs-human":
        counts.needsHuman++;
        break;
      case "failed":
        counts.failed++;
        break;
      case "done":
        counts.done++;
        break;
      default:
        counts.open++;
    }
  }
  counts.active = counts.open + counts.claimed + counts.verify + counts.needsHuman;
  return counts;
}

export function detectRecommendedLens({ focusedHc, coordinators, scopes, board, claimByPane }) {
  const coords = Array.isArray(coordinators) ? coordinators : [];
  const activeScopes = Array.isArray(scopes) ? scopes.filter((s) => s && s.state === "active") : [];
  const claims = claimByPane || {};
  const counts = boardStatusCounts(board);

  if (focusedHc && claims[focusedHc]) return "factory";
  if (focusedHc && coords.some((c) => c && c.pane === focusedHc)) return "router";
  if ((coords.length > 0 || activeScopes.length > 0) && counts.active === 0) return "router";
  if (counts.active > 0 && coords.length === 0) return "factory";
  return "ops";
}

export function sortPanesByUrgency(panesList, claimByPane, pendingByPane) {
  const rank = (p) => {
    const hasPending = pendingByPane && pendingByPane[p.id] > 0;
    const st = shortPaneStatus(p.status).badge;
    if (st === "blocked" || hasPending) return 0;
    if (st === "working") return 1;
    if (claimByPane && claimByPane[p.id]) return 2;
    if (st === "done") return 3;
    return 4;
  };
  return [...(panesList || [])].sort((a, b) => {
    const dr = rank(a) - rank(b);
    if (dr !== 0) return dr;
    return (a.id || "").localeCompare(b.id || "");
  });
}

export function paneStatusColor(status, t) {
  const badge = shortPaneStatus(status).badge;
  if (badge === "blocked") return t.red || t.blocked || t.accent;
  if (badge === "working") return t.ansi3 || t.working || t.accent;
  if (badge === "done") return t.done || t.ansi2 || t.accent;
  return t.border || t.dim;
}

export function findWorkspaceTab(spacesList) {
  if (!Array.isArray(spacesList)) return null;
  const ordered = [
    ...spacesList.filter((s) => s && s.active),
    ...spacesList.filter((s) => s && !s.active),
  ];
  for (const sp of ordered) {
    if (!sp || !Array.isArray(sp.tabs)) continue;
    for (const tab of sp.tabs) {
      if (tab && WORKSPACE_TAB_NAMES.has(tab.name)) {
        return { space: sp, tab };
      }
    }
  }
  return null;
}

export function lensColor(lens, t) {
  if (lens === "router") return t.ansi3 || t.working || t.accent;
  if (lens === "factory") return t.done || t.ansi2 || t.ansi6 || t.accent;
  if (lens === "pulse") return t.ansi5 || t.accent;
  return t.ansi6 || t.accent;
}

export function boardStatusColor(status, t) {
  if (status === "needs-human" || status === "failed") return t.red || t.blocked || t.accent;
  if (status === "verify") return t.ansi3 || t.working || t.accent;
  if (status === "claimed") return t.ansi6 || t.accent;
  if (status === "done") return t.done || t.ansi2 || t.muted;
  return t.muted;
}
