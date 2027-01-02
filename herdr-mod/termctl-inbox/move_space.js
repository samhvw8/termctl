import { div } from "gpui-kit";
import { v_flex, h_flex, Input } from "gpui-base";
import { panes, spaces, focused, props, closeOverlay, openOverlay, run, notify, shared } from "herdr";
import { btn, pill, shortPath, withAlpha } from "./helpers.js";

let moving = false;

function sleepMs(cx, ms) {
  if (cx && typeof cx.sleep === "function") {
    return cx.sleep(ms);
  }
  return Promise.resolve();
}

async function waitUntil(cx, predicate, timeoutMs = 3000, stepMs = 50) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    if (predicate()) return true;
    await sleepMs(cx, stepMs);
  }
  return predicate();
}

function normPath(p) {
  if (!p) return "";
  return String(p).replace(/\/+$/, "");
}

function spaceCoords(sp, tcState) {
  if (!sp || !tcState || !tcState.coordinatorsByPane) return [];
  const byPane = tcState.coordinatorsByPane;
  const termSet = new Set();
  const allPanes = (() => {
    try {
      return panes() || [];
    } catch (_) {
      return [];
    }
  })();
  const tabIds = new Set((sp.tabs || []).map((tb) => tb && tb.id).filter(Boolean));
  for (const p of allPanes) {
    if (p && p.terminal && (p.space === sp.id || tabIds.has(p.tab))) {
      termSet.add(`hc:${p.terminal}`);
    }
  }
  const out = [];
  for (const [paneId, info] of Object.entries(byPane)) {
    if (termSet.has(paneId)) {
      out.push(typeof info === "object" && info ? info : { pane: paneId });
    }
  }
  return out;
}

export function findSpaceOfTerminal(termAddr) {
  if (!termAddr) return { pane: null, space: null, tabId: null };
  let allPanes = [];
  let allSpaces = [];
  try {
    allPanes = panes() || [];
    allSpaces = spaces() || [];
  } catch (_) {
    return { pane: null, space: null, tabId: null };
  }
  const pane = allPanes.find((p) => p && p.terminal === termAddr) || null;
  if (!pane) return { pane: null, space: null, tabId: null };
  const space =
    allSpaces.find((s) => s && (s.id === pane.space || (Array.isArray(s.tabs) && s.tabs.some((tb) => tb && tb.id === pane.tab)))) ||
    null;
  return { pane, space, tabId: pane.tab || null };
}

function sameMachine(a, b) {
  return (a || null) === (b || null);
}

function paneCountInTab(tabId) {
  if (!tabId) return 0;
  try {
    return (panes() || []).filter((p) => p && p.tab === tabId && p.terminal).length;
  } catch (_) {
    return 0;
  }
}

export function listMoveSpaceCandidates(termAddr, sourceFolder, place, filterText) {
  const { space: sourceSpace } = findSpaceOfTerminal(termAddr);
  const srcMachine = sourceSpace ? (sourceSpace.machine || null) : null;
  const srcNorm = normPath(sourceFolder || (sourceSpace && sourceSpace.folder) || "");
  const q = String(filterText || "").trim().toLowerCase();
  const tcState = (() => {
    try {
      return shared("termctl.state") || {};
    } catch (_) {
      return {};
    }
  })();
  let allSpaces = [];
  try {
    allSpaces = spaces() || [];
  } catch (_) {
    allSpaces = [];
  }

  const rows = [];
  for (const sp of allSpaces) {
    if (!sp || !sp.id) continue;
    const isCurrent = Boolean(sourceSpace && sp.id === sourceSpace.id);
    if (isCurrent && place !== "tab") continue;
    const compatible = sameMachine(sp.machine, srcMachine);
    const spFolder = normPath(sp.folder || "");
    const sameRepo = Boolean(srcNorm && spFolder && (srcNorm === spFolder || srcNorm.startsWith(spFolder + "/") || spFolder.startsWith(srcNorm + "/")));
    const coords = spaceCoords(sp, tcState);
    const hasLead = coords.some((c) => Boolean(c.lead));
    const hasCoord = coords.length > 0;
    const tabCount = Array.isArray(sp.tabs) ? sp.tabs.length : 0;
    const hay = [sp.name, sp.folder, sp.branch, sp.machine].filter(Boolean).join(" ").toLowerCase();
    if (q && !hay.includes(q)) continue;
    rows.push({
      space: sp,
      isCurrent,
      compatible,
      sameRepo,
      hasLead,
      hasCoord,
      tabCount,
    });
  }

  rows.sort((a, b) => {
    if (a.isCurrent !== b.isCurrent) return a.isCurrent ? 1 : -1;
    if (a.compatible !== b.compatible) return a.compatible ? -1 : 1;
    if (a.sameRepo !== b.sameRepo) return a.sameRepo ? -1 : 1;
    if (a.hasLead !== b.hasLead) return a.hasLead ? -1 : 1;
    return String(a.space.name || "").localeCompare(String(b.space.name || ""));
  });
  return rows;
}

export function pickTopMoveTarget(termAddr, sourceFolder, place, filterText) {
  const rows = listMoveSpaceCandidates(termAddr, sourceFolder, place, filterText);
  return rows.find((r) => r.compatible && !r.isCurrent) || null;
}

function spaceIsActive(spaceId) {
  if (!spaceId) return false;
  try {
    return (spaces() || []).some((s) => s && s.id === spaceId && s.active) || focused()?.space === spaceId;
  } catch (_) {
    return false;
  }
}

async function recoverParkedTerminal(cx, termAddr, sourceSpaceId) {
  if (!termAddr) return;
  try {
    if (panes().some((p) => p && p.terminal === termAddr)) return;
  } catch (_) {}
  try {
    if (sourceSpaceId && (spaces() || []).some((s) => s && s.id === sourceSpaceId)) {
      run("space.select", { id: sourceSpaceId });
      await waitUntil(cx, () => spaceIsActive(sourceSpaceId), 2000, 40);
    }
    run("terminal.keep", { terminal: termAddr, place: "tab" });
    await waitUntil(cx, () => panes().some((p) => p && p.terminal === termAddr), 2500, 50);
  } catch (_) {}
}

export async function movePaneToSpace(cx, opts = {}) {
  const termAddr = opts.termAddr ? String(opts.termAddr).replace(/^hc:/, "") : "";
  if (!termAddr) {
    notify({ title: "Move Pane", body: "No terminal pane to move.", level: "info", timeout: 2200 });
    return false;
  }
  if (moving) {
    notify({ title: "Move Pane", body: "Another move is already in progress.", level: "info", timeout: 2000 });
    return false;
  }
  moving = true;

  let sourceSpaceId = null;
  let createdSpaceId = null;
  let parked = false;

  try {
    const { pane: srcPane, space: sourceSpace, tabId: srcTabId } = findSpaceOfTerminal(termAddr);
    if (!srcPane) {
      notify({ title: "Move Pane", body: `Terminal ${termAddr} is not mounted in a pane.`, level: "warning", timeout: 2500 });
      return false;
    }
    sourceSpaceId = sourceSpace ? sourceSpace.id : null;
    const srcMachine = sourceSpace ? (sourceSpace.machine || null) : null;
    let targetSpaceId = opts.targetSpaceId || "";
    let place = opts.place === "right" || opts.place === "down" ? opts.place : "tab";
    let placeholderTabId = null;
    let targetName = "";

    if (opts.createNewSpace) {
      const beforeIds = new Set((spaces() || []).map((s) => s && s.id).filter(Boolean));
      const newArgs = { focus: false };
      if (opts.newSpaceName && String(opts.newSpaceName).trim()) {
        newArgs.name = String(opts.newSpaceName).trim();
      }
      const folder = opts.newSpaceFolder || srcPane.cwd || (sourceSpace && sourceSpace.folder) || "";
      if (folder) newArgs.folder = folder;
      if (srcMachine) newArgs.machine = srcMachine;

      run("space.new", newArgs);
      let created = null;
      const appeared = await waitUntil(cx, () => {
        created = (spaces() || []).find((s) => s && s.id && !beforeIds.has(s.id)) || null;
        return Boolean(created);
      }, 4000, 50);
      if (!appeared || !created) {
        notify({ title: "Move Pane", body: "Timed out creating a new space.", level: "error", timeout: 3000 });
        return false;
      }
      targetSpaceId = created.id;
      createdSpaceId = created.id;
      targetName = created.name || opts.newSpaceName || "new space";
      await waitUntil(cx, () => {
        const cur = (spaces() || []).find((s) => s && s.id === targetSpaceId) || null;
        placeholderTabId = cur && Array.isArray(cur.tabs) && cur.tabs[0] ? cur.tabs[0].id : null;
        return Boolean(placeholderTabId);
      }, 500, 40);
      place = "tab";
    } else {
      const targetSpace = (spaces() || []).find((s) => s && s.id === targetSpaceId) || null;
      if (!targetSpace) {
        notify({ title: "Move Pane", body: "Target space no longer exists.", level: "warning", timeout: 2500 });
        return false;
      }
      if (!sameMachine(targetSpace.machine, srcMachine)) {
        notify({
          title: "Move Pane",
          body: "Cannot move a live terminal across machines.",
          level: "warning",
          timeout: 3000,
        });
        return false;
      }
      if (sourceSpaceId && targetSpaceId === sourceSpaceId && place === "tab" && paneCountInTab(srcTabId) <= 1) {
        notify({
          title: "Move Pane",
          body: "Pane is already the only pane in this tab.",
          level: "info",
          timeout: 2200,
        });
        return false;
      }
      targetName = targetSpace.name || targetSpace.id;
    }

    // 1. Park the live terminal (keeps the process running without restarting).
    parked = true;
    run("terminal.park", { terminal: termAddr });
    const didPark = await waitUntil(cx, () => !panes().some((p) => p && p.terminal === termAddr), 3000, 50);
    if (!didPark) {
      parked = false;
      if (createdSpaceId) {
        try {
          run("space.close", { id: createdSpaceId, confirmed: true });
        } catch (_) {}
      }
      notify({ title: "Move Pane", body: "Timed out waiting for pane to park.", level: "warning", timeout: 2600 });
      return false;
    }

    // 2. Focus destination space (and verify it actually became active before keeping).
    run("space.select", { id: targetSpaceId });
    const selectedDest = await waitUntil(cx, () => spaceIsActive(targetSpaceId), 2500, 40);
    if (!selectedDest) {
      notify({ title: "Move Pane", body: `Failed to switch to ${targetName}; restoring pane.`, level: "error", timeout: 3000 });
      await recoverParkedTerminal(cx, termAddr, sourceSpaceId);
      parked = false;
      if (createdSpaceId) {
        try {
          run("space.close", { id: createdSpaceId, confirmed: true });
        } catch (_) {}
      }
      return false;
    }

    if (place === "right" || place === "down") {
      const destSpace = (spaces() || []).find((s) => s && s.id === targetSpaceId) || null;
      const activeTab = destSpace && Array.isArray(destSpace.tabs)
        ? (destSpace.tabs.find((tb) => tb && tb.active) || destSpace.tabs[0] || null)
        : null;
      if (activeTab && activeTab.id) {
        run("tab.select", { id: activeTab.id });
        await sleepMs(cx, 60);
        const anchor = (panes() || []).find((p) => p && p.tab === activeTab.id && p.terminal) || null;
        if (anchor && anchor.terminal) {
          run("pane.focus", { terminal: anchor.terminal });
          await waitUntil(cx, () => focused()?.terminal === anchor.terminal, 600, 40);
        } else {
          place = "tab";
        }
      } else {
        place = "tab";
      }
    }

    // 3. Re-attach the live terminal in the destination space.
    run("terminal.keep", { terminal: termAddr, place });
    const kept = await waitUntil(cx, () => panes().some((p) => p && p.terminal === termAddr), 3500, 50);
    if (!kept) {
      notify({ title: "Move Pane", body: "Timed out placing pane in destination space; restoring.", level: "error", timeout: 3000 });
      await recoverParkedTerminal(cx, termAddr, sourceSpaceId);
      parked = false;
      return false;
    }
    parked = false;

    // 4. Close the placeholder tab only after the moved terminal is confirmed mounted.
    if (placeholderTabId) {
      await sleepMs(cx, 60);
      const stillHasTerm = panes().some((p) => p && p.terminal === termAddr && p.tab === placeholderTabId);
      if (!stillHasTerm) {
        run("tab.close", { id: placeholderTabId, confirmed: true });
      }
    }

    run("pane.focus", { terminal: termAddr });
    const placeLabel = place === "tab" ? "new tab" : place === "right" ? "split right" : "split down";
    notify({
      title: `Moved to ${targetName}`,
      body: `hc:${termAddr} (${placeLabel})`,
      level: "info",
      timeout: 2400,
    });
    return true;
  } catch (err) {
    notify({ title: "Move Pane failed", body: String(err && err.message ? err.message : err), level: "error", timeout: 3500 });
    return false;
  } finally {
    if (parked && !panes().some((p) => p && p.terminal === termAddr)) {
      await recoverParkedTerminal(cx, termAddr, sourceSpaceId);
    }
    moving = false;
  }
}

export async function movePaneRelativeSpace(cx, direction, termAddr) {
  const addr = termAddr ? String(termAddr).replace(/^hc:/, "") : (focused() && focused().terminal) || "";
  if (!addr) {
    notify({ title: "Move Pane", body: "No focused terminal pane.", level: "info", timeout: 2200 });
    return false;
  }
  const { space: sourceSpace } = findSpaceOfTerminal(addr);
  if (!sourceSpace) {
    notify({ title: "Move Pane", body: "Focused pane has no parent space.", level: "info", timeout: 2200 });
    return false;
  }
  const srcMachine = sourceSpace.machine || null;
  const compat = (spaces() || []).filter((s) => s && s.id && sameMachine(s.machine, srcMachine));
  if (compat.length < 2) {
    notify({ title: "Move Pane", body: "No other compatible space to move to.", level: "info", timeout: 2200 });
    return false;
  }
  const idx = compat.findIndex((s) => s.id === sourceSpace.id);
  const delta = direction === "prev" ? -1 : 1;
  const nextIdx = (idx + delta + compat.length) % compat.length;
  return movePaneToSpace(cx, { termAddr: addr, targetSpaceId: compat[nextIdx].id, place: "tab" });
}

function spaceStatusColor(status, t) {
  if (status === "blocked") return t.red || t.blocked || t.accent;
  if (status === "working") return t.ansi3 || t.working || t.accent;
  if (status === "done") return t.done || t.ansi2 || t.accent;
  return t.dim;
}

export function renderMoveSpaceDialog(v, t, cx) {
  const p = props() || {};
  const ov = p.overlay;
  const rawPane = p.targetPane || "";
  const termAddr = rawPane.replace(/^hc:/, "");
  const folder = p.targetFolder || "";
  const label = p.targetLabel || (termAddr ? `hc:${termAddr}` : "Pane");
  const { space: sourceSpace } = findSpaceOfTerminal(termAddr);
  const place = v.movePlace || "tab";
  const rows = listMoveSpaceCandidates(termAddr, folder, place, v.moveFilterText || "");
  const gold = t.ansi3 || t.working || t.accent;
  const teal = t.ansi6 || t.accent;
  const errColor = t.red || t.blocked || t.accent;
  const busy = Boolean(v.moveBusy);

  const close = () => {
    if (ov) closeOverlay(ov);
  };

  const triggerMove = async (targetSpaceId, opts = {}) => {
    if (v.moveBusy) return;
    v.moveBusy = true;
    v.moveErr = null;
    cx.notify();
    try {
      const ok = await movePaneToSpace(cx, {
        termAddr,
        targetSpaceId,
        place,
        ...opts,
      });
      if (ok) close();
    } finally {
      v.moveBusy = false;
      cx.notify();
    }
  };

  const placeTab = (id, text, val) => {
    const active = place === val;
    return div()
      .id(id)
      .flex_1()
      .h(26)
      .flex()
      .items_center()
      .justify_center()
      .rounded(6)
      .bg(active ? t.accent : "transparent")
      .text_size(11)
      .when(active, (el) => el.font_semibold().text_color(t.accent_foreground || t.background))
      .when(!active, (el) => el.font_medium().text_color(t.muted).hover((s) => s.bg(t.hover).text_color(t.foreground)))
      .cursor_pointer()
      .on_click((_e, cx) => {
        cx.stop_propagation();
        v.movePlace = val;
        cx.notify();
      })
      .child(text);
  };

  return v_flex()
    .id("move-space-dialog-root")
    .w_full()
    .p(14)
    .gap(11)
    .bg(t.surface || t.background)
    .text_color(t.foreground)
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
                .gap(6)
                .items_center()
                .child(div().truncate().text_size(13.5).font_semibold().text_color(t.foreground).child(`Move ${label}`))
                .when(Boolean(sourceSpace && sourceSpace.name), (el) =>
                  el.child(pill("ms-src-space", sourceSpace.name, t.muted, t.raised, 9.5, false))
                )
            )
            .child(
              div()
                .truncate()
                .text_size(10.5)
                .text_color(t.dim)
                .child([termAddr ? `hc:${termAddr}` : "", folder ? shortPath(folder) : ""].filter(Boolean).join(" · "))
            )
        )
        .child(
          div()
            .id("ms-esc-btn")
            .flex_none()
            .px(5)
            .py(2)
            .rounded(4)
            .bg(t.raised)
            .text_size(9.5)
            .text_color(t.dim)
            .cursor_pointer()
            .hover((s) => s.text_color(t.foreground))
            .on_click((_e, cx) => {
              cx.stop_propagation();
              close();
            })
            .child("Esc")
        )
        .child(btn(t, "ms-close", "×", false, close))
    )
    .when(Boolean(v.moveErr), (el) =>
      el.child(
        div()
          .p(8)
          .rounded(7)
          .bg(withAlpha(errColor, "18", t.raised))
          .border_1()
          .border_color(errColor)
          .text_size(10.5)
          .text_color(errColor)
          .child(v.moveErr)
      )
    )
    .child(
      h_flex()
        .p(3)
        .gap(3)
        .rounded(8)
        .bg(t.raised)
        .border_1()
        .border_color(t.border)
        .child(placeTab("ms-place-tab", "New Tab", "tab"))
        .child(placeTab("ms-place-right", "Split Right", "right"))
        .child(placeTab("ms-place-down", "Split Down", "down"))
    )
    .child(
      v_flex()
        .gap(4)
        .child(
          Input.new(v.moveFilterInput)
            .w_full()
            .h(30)
            .px(9)
            .rounded(7)
            .border_1()
            .border_color(t.input)
            .bg(t.background)
            .text_size(11.5)
            .text_color(t.foreground)
        )
        .child(div().text_size(9.5).text_color(t.dim).child("Filter spaces by name, folder, or branch · Enter moves to top match"))
    )
    .child(
      div()
        .max_h(290)
        .overflow_y_scrollbar()
        .child(
          v_flex()
            .gap(5)
            .when(rows.length === 0, (el) =>
              el.child(
                div()
                  .p(16)
                  .rounded(8)
                  .bg(t.raised)
                  .text_size(11)
                  .text_color(t.dim)
                  .child("No matching spaces. Use \"+ New Space\" below to break this pane out.")
              )
            )
            .children(
              rows.map((r) => {
                const sp = r.space;
                const dotCol = spaceStatusColor(sp.status, t);
                const disabled = !r.compatible || busy;
                return h_flex()
                  .id(`ms-row-${sp.id}`)
                  .p(8)
                  .gap(8)
                  .items_center()
                  .rounded(8)
                  .bg(r.compatible ? t.background : t.raised)
                  .border_1()
                  .border_color(r.sameRepo && !r.isCurrent ? teal : t.border)
                  .when(!r.compatible, (el) => el.opacity(0.55))
                  .when(r.compatible && !busy, (el) =>
                    el
                      .cursor_pointer()
                      .hover((s) => s.bg(t.hover || t.raised).border_color(r.sameRepo ? teal : t.accent))
                      .on_click((_e, cx) => {
                        cx.stop_propagation();
                        triggerMove(sp.id);
                      })
                  )
                  .child(div().size(7).flex_none().rounded(4).bg(dotCol))
                  .child(
                    v_flex()
                      .flex_1()
                      .min_w(0)
                      .gap(2)
                      .child(
                        h_flex()
                          .gap(5)
                          .items_center()
                          .child(div().truncate().text_size(11.5).font_semibold().text_color(t.foreground).child(sp.name || sp.id))
                          .when(r.isCurrent, (e2) => e2.child(pill(`ms-cur-${sp.id}`, "CURRENT", t.muted, t.raised, 8.5, false)))
                          .when(r.sameRepo && !r.isCurrent, (e2) => e2.child(pill(`ms-sr-${sp.id}`, "SAME REPO", teal, withAlpha(teal, "22", t.raised), 8.5, true)))
                          .when(r.hasLead, (e2) => e2.child(pill(`ms-ld-${sp.id}`, "★ LEAD", gold, withAlpha(gold, "22", t.raised), 8.5, true)))
                          .when(!r.hasLead && r.hasCoord, (e2) => e2.child(pill(`ms-co-${sp.id}`, "COORD", teal, withAlpha(teal, "1a", t.raised), 8.5, true)))
                          .when(!r.compatible, (e2) => e2.child(pill(`ms-rm-${sp.id}`, sp.machine || "REMOTE", t.dim, t.raised, 8.5, false)))
                      )
                      .child(
                        div()
                          .truncate()
                          .text_size(10)
                          .text_color(t.dim)
                          .child([sp.folder ? shortPath(sp.folder) : "", sp.branch || "", `${r.tabCount} tab${r.tabCount === 1 ? "" : "s"}`].filter(Boolean).join(" · "))
                      )
                  )
                  .when(r.compatible, (el) =>
                    el.child(div().flex_none().text_size(10.5).font_medium().text_color(r.sameRepo ? teal : t.accent).child("Move →"))
                  );
              })
            )
        )
    )
    .child(
      h_flex()
        .pt(2)
        .gap(6)
        .items_center()
        .child(
          btn(
            t,
            "ms-new-space",
            (v.moveFilterText || "").trim() ? `+ New Space "${(v.moveFilterText || "").trim()}"` : "+ Move to New Space",
            true,
            () =>
              triggerMove("", {
                createNewSpace: true,
                newSpaceName: (v.moveFilterText || "").trim(),
                newSpaceFolder: folder,
              }),
            busy
          )
        )
        .child(
          btn(t, "ms-switch-role", "Role…", false, () => {
            close();
            openOverlay({
              mod: "termctl-inbox",
              kind: "dialog",
              width: 500,
              props: { mode: "role-picker", targetPane: `hc:${termAddr}`, targetFolder: folder, targetLabel: label },
            });
          })
        )
        .child(div().flex_1())
        .child(btn(t, "ms-done-close", "Close", false, close))
    );
}
