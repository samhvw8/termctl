import { div } from "gpui-kit";
import { v_flex, h_flex } from "gpui-base";
import { panes, spaces, focused, props, closeOverlay, run, notify, shared, setShared, home, exec } from "herdr";
import {
  btn,
  pill,
  shortPath,
  withAlpha,
  normPath,
  baseName,
  machineKey,
  rootKey,
  resolveRoot,
  sameMachine,
  isGenericSpaceName,
  isAgentPane,
  buildGenericDirs,
  toggleDotChip,
} from "./helpers.js";
import { findSpaceOfTerminal, movePaneToSpace } from "./move_space.js";

export const ROOT_PROBE_SCRIPT = [
  "d=\"$1\"; shift",
  "case \"$d\" in",
  "  \"~\") d=\"$HOME\" ;;",
  "  \"~/\"*) d=\"$HOME/${d#~/}\" ;;",
  "esac",
  "[ -d \"$d\" ] || exit 1",
  "if command -v git >/dev/null 2>&1; then",
  "  g=$(git -C \"$d\" rev-parse --path-format=absolute --git-common-dir 2>/dev/null || true)",
  "  case \"$g\" in",
  "    */.git)",
  "      r=\"${g%/.git}\"",
  "      [ -n \"$r\" ] || r=\"/\"",
  "      printf 'git\\t%s\\n' \"$r\"",
  "      exit 0",
  "      ;;",
  "  esac",
  "  t=$(git -C \"$d\" rev-parse --show-toplevel 2>/dev/null || true)",
  "  if [ -n \"$t\" ]; then",
  "    printf 'git\\t%s\\n' \"$t\"",
  "    exit 0",
  "  fi",
  "fi",
  "found=\"\"",
  "cur=\"$d\"",
  "while [ -n \"$cur\" ] && [ \"$cur\" != \"/\" ]; do",
  "  [ \"$cur\" = \"$HOME\" ] && break",
  "  [ \"$cur\" = \"/tmp\" ] && break",
  "  [ \"$cur\" = \"/private/tmp\" ] && break",
  "  stop_hit=0",
  "  for s in \"$@\"; do",
  "    case \"$s\" in",
  "      \"~\") s=\"$HOME\" ;;",
  "      \"~/\"*) s=\"$HOME/${s#~/}\" ;;",
  "    esac",
  "    if [ \"$cur\" = \"$s\" ]; then",
  "      stop_hit=1",
  "      break",
  "    fi",
  "  done",
  "  [ \"$stop_hit\" -eq 1 ] && break",
  "  for m in .git AGENTS.md CLAUDE.md .okf mise.toml package.json go.mod Cargo.toml pyproject.toml; do",
  "    if [ -e \"$cur/$m\" ]; then",
  "      found=\"$cur\"",
  "      break",
  "    fi",
  "  done",
  "  parent=$(dirname \"$cur\")",
  "  [ \"$parent\" = \"$cur\" ] && break",
  "  cur=\"$parent\"",
  "done",
  "if [ -n \"$found\" ]; then",
  "  printf 'marker\\t%s\\n' \"$found\"",
  "  exit 0",
  "fi",
  "exit 1"
].join("\n");

function buildSpaceLookups(allSpaces) {
  const spaceById = new Map();
  const spaceByTabId = new Map();
  for (const sp of allSpaces || []) {
    if (!sp || !sp.id) continue;
    spaceById.set(sp.id, sp);
    if (Array.isArray(sp.tabs)) {
      for (const tb of sp.tabs) {
        if (tb && tb.id) spaceByTabId.set(tb.id, sp);
      }
    }
  }
  return {
    spaceById,
    spaceByTabId,
    findForPane(p) {
      if (!p) return null;
      if (p.space && spaceById.has(p.space)) return spaceById.get(p.space);
      if (p.tab && spaceByTabId.has(p.tab)) return spaceByTabId.get(p.tab);
      return null;
    },
  };
}

function paneLabel(p) {
  const title = p.title && p.title !== p.terminal && !/^t\d+$/.test(p.title) ? p.title : "";
  return p.name || (p.program && p.program.name) || title || `hc:${p.terminal}`;
}

async function loadRegroupRootsAsync(v, cx) {
  const seq = (v.regroupProbeSeq || 0) + 1;
  v.regroupProbeSeq = seq;
  v.regroupLoading = true;
  v.regroupErr = null;
  cx.notify();
  try {
    const allPanes = panes() || [];
    const allSpaces = spaces() || [];
    const homeDir = home();
    const lookups = buildSpaceLookups(allSpaces);
    const generic = buildGenericDirs(allSpaces, {}, homeDir);

    const unique = new Map();
    const addEntry = (machine, rawDir) => {
      const dir = String(rawDir || "").trim();
      if (!dir) return;
      const m = machineKey(machine);
      const key = rootKey(m, dir);
      if (!unique.has(key)) {
        unique.set(key, { key, machine: m || null, rawDir: dir });
      }
    };

    for (const p of allPanes) {
      if (!p || !p.cwd) continue;
      const sp = lookups.findForPane(p);
      addEntry(sp ? sp.machine : null, p.cwd);
    }
    for (const sp of allSpaces) {
      if (!sp || !sp.folder) continue;
      addEntry(sp.machine, sp.folder);
    }

    const entries = Array.from(unique.values());
    if (entries.length === 0) {
      if (v.regroupProbeSeq === seq) v.regroupRoots = {};
      return;
    }

    const nextRoots = {};
    let execErrors = 0;

    await Promise.all(
      entries.map(async (entry) => {
        const stopDirs = generic.stopDirsFor(entry.machine);
        const args = ["-c", ROOT_PROBE_SCRIPT, "regroup-root", entry.rawDir, ...stopDirs];
        const opts = entry.machine ? { on: entry.machine, timeout: 2000 } : { timeout: 2000 };
        try {
          const res = await exec("sh", args, opts);
          if (!res || res.code === 127) {
            execErrors++;
            return;
          }
          if (res.code === 0 && res.stdout) {
            const firstLine = String(res.stdout).split(/\r?\n/, 1)[0] || "";
            const tabIdx = firstLine.indexOf("\t");
            const resolved = tabIdx >= 0 ? normPath(firstLine.slice(tabIdx + 1)) : "";
            if (resolved) nextRoots[entry.key] = resolved;
          }
        } catch (_) {
          execErrors++;
        }
      })
    );

    if (v.regroupProbeSeq !== seq) return;
    v.regroupRoots = nextRoots;
    if (execErrors === entries.length) {
      v.regroupErr = "Shell root probe unavailable — using space-prefix and exact folder matching.";
    }
  } finally {
    if (v.regroupProbeSeq === seq) {
      v.regroupProbedOnce = true;
      v.regroupLoading = false;
      cx.notify();
    }
  }
}

export function loadRegroupRoots(v, cx) {
  cx.spawn(async (spawnCx) => {
    await loadRegroupRootsAsync(v, spawnCx);
  });
}

export function computeRegroupPlan(opts = {}) {
  const scope = opts.scope === "current" ? "current" : "all";
  const filter = opts.filter === "all" ? "all" : "agents";
  const allowNewSpaces = opts.allowNewSpaces !== false;
  const roots = opts.roots || {};

  const hasInjectedPanes = Array.isArray(opts.allPanes);
  const hasInjectedSpaces = Array.isArray(opts.allSpaces);

  let allPanes = hasInjectedPanes ? opts.allPanes : [];
  let allSpaces = hasInjectedSpaces ? opts.allSpaces : [];
  let foc = null;
  let homeDir = opts.homeDir;

  if (!hasInjectedPanes) {
    try {
      allPanes = panes() || [];
    } catch (_) {}
  }
  if (!hasInjectedSpaces) {
    try {
      allSpaces = spaces() || [];
    } catch (_) {}
  }
  if (homeDir === undefined) {
    try {
      homeDir = home();
    } catch (_) {
      homeDir = "";
    }
  }
  if (opts.currentSpaceId === undefined) {
    try {
      foc = focused() || null;
    } catch (_) {}
  }

  let leadPane = opts.leadPane !== undefined ? String(opts.leadPane || "") : "";
  if (opts.leadPane === undefined) {
    try {
      const tcState = shared("termctl.state") || {};
      leadPane = String(tcState.leadCoordinator || "");
    } catch (_) {}
  }

  const currentSpaceId =
    opts.currentSpaceId !== undefined
      ? String(opts.currentSpaceId || "")
      : (foc && foc.space) || (allSpaces.find((s) => s && s.active)?.id) || "";

  const generic = buildGenericDirs(allSpaces, roots, homeDir);
  const lookups = buildSpaceLookups(allSpaces);
  const findSpace = (p) => {
    const sp = lookups.findForPane(p);
    if (sp) return sp;
    if (hasInjectedSpaces) return null;
    return findSpaceOfTerminal(p.terminal).space;
  };

  // Group panes by space for Tier 4 majority-root inference when sp.folder is empty/generic.
  const panesBySpaceId = new Map();
  for (const p of allPanes) {
    if (!p || !p.terminal) continue;
    const sp = findSpace(p);
    if (!sp || !sp.id) continue;
    if (!panesBySpaceId.has(sp.id)) panesBySpaceId.set(sp.id, []);
    panesBySpaceId.get(sp.id).push(p);
  }

  const spacePrimaryRoot = new Map();
  const spaceHasExplicitRoot = new Map();
  for (const sp of allSpaces) {
    if (!sp || !sp.id) continue;
    const m = machineKey(sp.machine);
    const folderRoot = resolveRoot(m, sp.folder, roots, homeDir);
    if (folderRoot && !generic.isGeneric(m, folderRoot)) {
      spacePrimaryRoot.set(sp.id, folderRoot);
      spaceHasExplicitRoot.set(sp.id, true);
      continue;
    }
    const spPanes = panesBySpaceId.get(sp.id) || [];
    const spNameLower = String(sp.name || "").trim().toLowerCase();
    const counts = new Map();
    let total = 0;
    for (const p of spPanes) {
      const r = resolveRoot(m, p.cwd, roots, homeDir);
      if (!r || generic.isGeneric(m, r)) continue;
      counts.set(r, (counts.get(r) || 0) + 1);
      total++;
    }
    if (counts.size === 1) {
      const [onlyRoot] = counts.keys();
      const baseMatch = !isGenericSpaceName(spNameLower) && baseName(onlyRoot).toLowerCase() === spNameLower;
      if (total >= 2 || baseMatch) {
        spacePrimaryRoot.set(sp.id, onlyRoot);
        spaceHasExplicitRoot.set(sp.id, false);
      }
    } else if (counts.size > 1) {
      for (const [candRoot, cnt] of counts.entries()) {
        if (cnt > total / 2) {
          spacePrimaryRoot.set(sp.id, candRoot);
          spaceHasExplicitRoot.set(sp.id, false);
          break;
        }
      }
    }
  }

  const explicitSpacesByMachineRoot = new Map();
  const spacesByMachineRoot = new Map();
  const spacesByMachineName = new Map();
  const explicitSpaceRootsByMachine = new Map();

  for (const sp of allSpaces) {
    if (!sp || !sp.id) continue;
    const m = machineKey(sp.machine);
    const primaryRoot = spacePrimaryRoot.get(sp.id) || "";
    const explicit = Boolean(spaceHasExplicitRoot.get(sp.id));
    if (primaryRoot && !generic.isGeneric(m, primaryRoot)) {
      const k = rootKey(m, primaryRoot);
      if (explicit && !explicitSpacesByMachineRoot.has(k)) {
        explicitSpacesByMachineRoot.set(k, sp);
      }
      const prev = spacesByMachineRoot.get(k);
      if (!prev || (explicit && !spaceHasExplicitRoot.get(prev.id))) {
        spacesByMachineRoot.set(k, sp);
      }
    }
    const nameLower = String(sp.name || "").trim().toLowerCase();
    if (!isGenericSpaceName(nameLower)) {
      const nk = `${m}::${nameLower}`;
      const prev = spacesByMachineName.get(nk);
      if (!prev || (explicit && !spaceHasExplicitRoot.get(prev.id))) {
        spacesByMachineName.set(nk, sp);
      }
    }
  }

  for (const [k, sp] of explicitSpacesByMachineRoot.entries()) {
    const sep = k.indexOf("::");
    const m = sep >= 0 ? k.slice(0, sep) : "";
    const root = sep >= 0 ? k.slice(sep + 2) : k;
    if (!explicitSpaceRootsByMachine.has(m)) explicitSpaceRootsByMachine.set(m, []);
    explicitSpaceRootsByMachine.get(m).push({ root, sp });
  }
  for (const list of explicitSpaceRootsByMachine.values()) {
    list.sort((a, b) => b.root.length - a.root.length);
  }

  const moves = [];
  let alreadyGrouped = 0;
  let skipped = 0;

  const pushExistingMove = (p, srcSpace, destSpace, paneRoot) => {
    moves.push({
      id: p.terminal,
      termAddr: p.terminal,
      label: paneLabel(p),
      cwd: p.cwd || "",
      targetRoot: paneRoot,
      machine: srcSpace.machine || null,
      fromSpaceId: srcSpace.id,
      fromSpaceName: srcSpace.name || srcSpace.id,
      toSpaceId: destSpace.id,
      toSpaceName: destSpace.name || destSpace.id,
      createNewSpace: false,
      newSpaceName: "",
      newSpaceFolder: "",
    });
  };

  for (const p of allPanes) {
    if (!p || !p.terminal) continue;
    const srcSpace = findSpace(p);
    if (!srcSpace) {
      skipped++;
      continue;
    }
    if (scope === "current" && srcSpace.id !== currentSpaceId) continue;
    if (filter === "agents" && !isAgentPane(p)) {
      skipped++;
      continue;
    }
    if (leadPane && `hc:${p.terminal}` === leadPane) {
      skipped++;
      continue;
    }

    const m = machineKey(srcSpace.machine);
    const rawRoot = resolveRoot(m, p.cwd, roots, homeDir);
    if (!rawRoot || generic.isGeneric(m, rawRoot)) {
      skipped++;
      continue;
    }

    // Tier 2: longest explicit existing-space prefix match when no explicit space owns rawRoot directly.
    let paneRoot = rawRoot;
    if (!explicitSpacesByMachineRoot.has(rootKey(m, rawRoot))) {
      const candidates = explicitSpaceRootsByMachine.get(m) || [];
      for (const entry of candidates) {
        if (rawRoot === entry.root || rawRoot.startsWith(entry.root + "/")) {
          paneRoot = entry.root;
          break;
        }
      }
    }

    const srcRoot = spacePrimaryRoot.get(srcSpace.id) || "";
    if (srcRoot && srcRoot === paneRoot) {
      alreadyGrouped++;
      continue;
    }

    const candidateName = baseName(paneRoot);
    const candidateLower = candidateName.toLowerCase();
    const srcNameLower = String(srcSpace.name || "").trim().toLowerCase();

    // Tier 1/2/3/5 exact root match (explicit preferred over inferred), then Tier 4 same-machine space-name fallback.
    let destSpace =
      explicitSpacesByMachineRoot.get(rootKey(m, paneRoot)) ||
      spacesByMachineRoot.get(rootKey(m, paneRoot)) ||
      null;
    if (!destSpace && !isGenericSpaceName(candidateLower)) {
      if (srcNameLower === candidateLower) {
        alreadyGrouped++;
        continue;
      }
      destSpace = spacesByMachineName.get(`${m}::${candidateLower}`) || null;
    }

    if (destSpace && sameMachine(destSpace.machine, srcSpace.machine)) {
      if (destSpace.id === srcSpace.id) {
        alreadyGrouped++;
        continue;
      }
      pushExistingMove(p, srcSpace, destSpace, paneRoot);
      continue;
    }

    if (allowNewSpaces) {
      if (isGenericSpaceName(candidateLower)) {
        skipped++;
        continue;
      }
      // Hard guard: never propose "+ NEW SPACE <name>" when already in a space of that name.
      if (srcNameLower && srcNameLower === candidateLower) {
        alreadyGrouped++;
        continue;
      }
      const byName = !isGenericSpaceName(candidateLower)
        ? (spacesByMachineName.get(`${m}::${candidateLower}`) || null)
        : null;
      if (byName && sameMachine(byName.machine, srcSpace.machine)) {
        if (byName.id === srcSpace.id) {
          alreadyGrouped++;
          continue;
        }
        pushExistingMove(p, srcSpace, byName, paneRoot);
        continue;
      }
      moves.push({
        id: p.terminal,
        termAddr: p.terminal,
        label: paneLabel(p),
        cwd: p.cwd || "",
        targetRoot: paneRoot,
        machine: srcSpace.machine || null,
        fromSpaceId: srcSpace.id,
        fromSpaceName: srcSpace.name || srcSpace.id,
        toSpaceId: "",
        toSpaceName: candidateName,
        createNewSpace: true,
        newSpaceName: candidateName,
        newSpaceFolder: paneRoot,
      });
    } else {
      skipped++;
    }
  }

  return { moves, alreadyGrouped, skipped };
}

export async function executeRegroupPlan(cx, moves) {
  if (!Array.isArray(moves) || moves.length === 0) return;
  const createdByRoot = new Map();
  let moved = 0;

  for (const m of moves) {
    const key = rootKey(m.machine, m.targetRoot);
    let targetSpaceId = m.toSpaceId || "";
    let createNewSpace = Boolean(m.createNewSpace);
    if (createNewSpace && createdByRoot.has(key)) {
      targetSpaceId = createdByRoot.get(key);
      createNewSpace = false;
    }
    const ok = await movePaneToSpace(cx, {
      termAddr: m.termAddr,
      targetSpaceId,
      place: "tab",
      createNewSpace,
      newSpaceName: m.newSpaceName || "",
      newSpaceFolder: m.newSpaceFolder || "",
      silent: true,
    });
    if (ok) {
      moved++;
      if (createNewSpace) {
        const dest = findSpaceOfTerminal(m.termAddr).space;
        if (dest && dest.id) {
          createdByRoot.set(key, dest.id);
        }
      }
    }
  }

  notify({
    title: "Regroup complete",
    body: `Moved ${moved} of ${moves.length} pane${moves.length === 1 ? "" : "s"}`,
    level: moved === moves.length ? "info" : "warning",
    timeout: 3000,
  });
}

function segPill(t, id, label, active, onClick) {
  return div()
    .id(id)
    .px(8)
    .h(22)
    .flex()
    .items_center()
    .rounded(5)
    .text_size(10)
    .when(active, (el) => el.bg(t.surface || t.background).border_1().border_color(t.accent).font_semibold().text_color(t.foreground))
    .when(!active, (el) => el.font_medium().text_color(t.muted).hover((s) => s.bg(t.hover || t.background).text_color(t.foreground)))
    .cursor_pointer()
    .on_click((_e, cx) => {
      cx.stop_propagation();
      onClick(cx);
    })
    .child(label);
}

export function renderRegroupDialog(v, t, cx) {
  const p = props() || {};
  const ov = p.overlay;
  const scope = v.regroupScope || "all";
  const filter = v.regroupFilter || "agents";
  const allowNewSpaces = v.regroupAllowNew !== false;
  const excluded = v.regroupExcluded || new Set();
  const initialProbing = Boolean(v.regroupLoading && !v.regroupProbedOnce);
  const busy = Boolean(v.regroupBusy);
  const plan = initialProbing
    ? { moves: [], alreadyGrouped: 0, skipped: 0 }
    : computeRegroupPlan({
        scope,
        filter,
        allowNewSpaces,
        roots: v.regroupRoots || {},
      });
  const selected = plan.moves.filter((m) => !excluded.has(m.id));
  const teal = t.ansi6 || t.accent;
  const gold = t.ansi3 || t.working || t.accent;
  const close = () => {
    if (ov) closeOverlay(ov);
  };

  const applySelected = (clickCx) => {
    if (selected.length === 0 || busy || v.regroupLoading) return;
    const req = { seq: Date.now(), moves: selected };
    const inboxAlive = (() => {
      try {
        return Boolean(shared("termctl.inboxAlive"));
      } catch (_) {
        return false;
      }
    })();
    if (inboxAlive) {
      setShared("termctl.regroupRequest", req);
      close();
      run("termctl-inbox.exec-regroup");
      return;
    }
    clickCx.spawn(async (spawnCx) => {
      v.regroupBusy = true;
      spawnCx.notify();
      try {
        await executeRegroupPlan(spawnCx, selected);
        close();
      } finally {
        v.regroupBusy = false;
        spawnCx.notify();
      }
    });
  };

  return v_flex()
    .id("regroup-dialog-root")
    .w_full()
    .p(14)
    .gap(11)
    .bg(t.surface || t.background)
    .text_color(t.foreground)
    // Header
    .child(
      h_flex()
        .gap(8)
        .items_start()
        .child(
          v_flex()
            .flex_1()
            .min_w(0)
            .gap(3)
            .child(
              h_flex()
                .min_w(0)
                .gap(6)
                .items_center()
                .child(div().min_w(0).truncate().text_size(13.5).font_semibold().text_color(t.foreground).child("Regroup Panes by Repo / Folder"))
                .when(!initialProbing, (el) =>
                  el.child(
                    pill(
                      "rg-sum-pill",
                      `${selected.length} move${selected.length === 1 ? "" : "s"} · ${plan.alreadyGrouped} ok · ${plan.skipped} skip`,
                      selected.length > 0 ? teal : t.muted,
                      selected.length > 0 ? withAlpha(teal, "22", t.raised) : t.raised,
                      9.5,
                      true
                    )
                  )
                )
            )
            .child(
              div()
                .text_size(10)
                .text_color(t.dim)
                .child("Groups by git root, space prefix, or project markers. Generic folders and Lead Router stay put.")
            )
        )
        .child(btn(t, "rg-close", "×", false, close).w(24).px(0).justify_center().tooltip("Close (Esc)"))
    )
    // Controls
    .child(
      h_flex()
        .gap(6)
        .items_center()
        .flex_wrap()
        .child(
          h_flex()
            .p(2)
            .gap(2)
            .rounded(6)
            .bg(t.raised)
            .border_1()
            .border_color(t.border)
            .child(segPill(t, "rg-sc-all", "All Spaces", scope === "all", (c) => { v.regroupScope = "all"; c.notify(); }))
            .child(segPill(t, "rg-sc-cur", "Current Space", scope === "current", (c) => { v.regroupScope = "current"; c.notify(); }))
        )
        .child(
          h_flex()
            .p(2)
            .gap(2)
            .rounded(6)
            .bg(t.raised)
            .border_1()
            .border_color(t.border)
            .child(segPill(t, "rg-fl-ag", "Agents Only", filter === "agents", (c) => { v.regroupFilter = "agents"; c.notify(); }))
            .child(segPill(t, "rg-fl-all", "Agents + Shells", filter === "all", (c) => { v.regroupFilter = "all"; c.notify(); }))
        )
        .child(
          toggleDotChip(
            t,
            "rg-new-toggle",
            allowNewSpaces ? "New Spaces: ON" : "New Spaces: OFF",
            allowNewSpaces,
            (c) => {
              v.regroupAllowNew = !allowNewSpaces;
              c.notify();
            },
            { activeBorder: t.accent, onColor: t.accent, tooltip: "Allow creating a new space when no existing space matches" }
          )
        )
    )
    .when(Boolean(v.regroupErr), (el) =>
      el.child(
        div()
          .p(7)
          .rounded(6)
          .bg(withAlpha(gold, "18", t.raised))
          .border_1()
          .border_color(gold)
          .text_size(10)
          .text_color(gold)
          .child(v.regroupErr)
      )
    )
    .when(Boolean(v.regroupLoading && !initialProbing), (el) =>
      el.child(div().text_size(10.5).text_color(t.dim).child("Refreshing repo and project roots…"))
    )
    // Preview list
    .child(
      div()
        .id("rg-list-scroll")
        .max_h(320)
        .overflow_y_scrollbar()
        .child(
          v_flex()
            .gap(5)
            .when(initialProbing, (el) =>
              el.child(
                div()
                  .p(16)
                  .rounded(8)
                  .bg(t.raised)
                  .text_size(11)
                  .text_color(t.dim)
                  .child("Resolving repo and project roots…")
              )
            )
            .when(!initialProbing && plan.moves.length === 0, (el) =>
              el.child(
                div()
                  .p(16)
                  .rounded(8)
                  .bg(t.raised)
                  .text_size(11)
                  .text_color(t.dim)
                  .child("Everything in scope is already grouped by repo / folder.")
              )
            )
            .children(
              plan.moves.map((m) => {
                const included = !excluded.has(m.id);
                return h_flex()
                  .id(`rg-row-${m.id}`)
                  .p(8)
                  .gap(8)
                  .items_center()
                  .rounded(8)
                  .bg(included ? t.background : t.raised)
                  .border_1()
                  .border_color(included ? (m.createNewSpace ? gold : teal) : t.border)
                  .when(!included || busy, (el) => el.opacity(0.6))
                  .when(!busy, (el) =>
                    el
                      .cursor_pointer()
                      .hover((s) => s.border_color(m.createNewSpace ? gold : teal))
                      .on_click((_e, clickCx) => {
                        clickCx.stop_propagation();
                        if (excluded.has(m.id)) {
                          excluded.delete(m.id);
                        } else {
                          excluded.add(m.id);
                        }
                        v.regroupExcluded = excluded;
                        clickCx.notify();
                      })
                  )
                  .child(
                    div()
                      .size(16)
                      .flex_none()
                      .flex()
                      .items_center()
                      .justify_center()
                      .rounded(4)
                      .when(included, (e2) => e2.bg(t.accent).text_color(t.accent_foreground || t.background))
                      .when(!included, (e2) => e2.border_1().border_color(t.input).text_color(t.dim))
                      .text_size(10)
                      .font_semibold()
                      .child(included ? "✓" : "")
                  )
                  .child(
                    v_flex()
                      .flex_1()
                      .min_w(0)
                      .gap(2)
                      .child(
                        h_flex()
                          .min_w(0)
                          .gap(5)
                          .items_center()
                          .child(div().min_w(0).truncate().text_size(11.5).font_semibold().text_color(t.foreground).child(m.label))
                          .child(div().flex_none().text_size(9.5).text_color(t.dim).child(`hc:${m.termAddr}`))
                          .when(m.createNewSpace, (e2) =>
                            e2.child(pill(`rg-ns-${m.id}`, "+ NEW SPACE", gold, withAlpha(gold, "22", t.raised), 8.5, true))
                          )
                      )
                      .child(
                        div()
                          .min_w(0)
                          .truncate()
                          .text_size(10)
                          .text_color(t.muted)
                          .child(`${m.fromSpaceName} → ${m.createNewSpace ? `+ ${m.newSpaceName}` : m.toSpaceName}  ·  ${shortPath(m.targetRoot)}`)
                      )
                  );
              })
            )
        )
    )
    // Footer
    .child(
      h_flex()
        .pt(2)
        .gap(6)
        .items_center()
        .when(plan.moves.length > 1, (el) =>
          el
            .child(
              btn(t, "rg-sel-all", "All", false, (c) => {
                v.regroupExcluded = new Set();
                c.notify();
              }, busy)
            )
            .child(
              btn(t, "rg-sel-none", "None", false, (c) => {
                v.regroupExcluded = new Set(plan.moves.map((m) => m.id));
                c.notify();
              }, busy)
            )
        )
        .child(
          btn(
            t,
            "rg-refresh",
            v.regroupLoading ? "Probing…" : "Refresh",
            false,
            (c) => loadRegroupRoots(v, c),
            Boolean(v.regroupLoading || busy)
          )
        )
        .child(div().flex_1())
        .child(btn(t, "rg-cancel", "Close", false, close))
        .child(
          btn(
            t,
            "rg-apply",
            `Apply (${selected.length})`,
            true,
            applySelected,
            selected.length === 0 || Boolean(v.regroupLoading || busy)
          )
        )
    );
}
