import { div } from "gpui-kit";
import { v_flex, h_flex, Input } from "gpui-base";
import {
  withAlpha,
  shortPath,
  riskColors,
  ttlText,
  ttlUrgency,
  btn,
  pill,
  boardStatusCounts,
  boardStatusColor,
  resolveClaimPane,
  partitionScopeTasks,
  sortPanesByUrgency,
  shortAge,
} from "./helpers.js";
import {
  renderNoteCard,
  renderPreviewDrawer,
  renderAttentionStrip,
  renderFocusedContextCard,
  renderCoordCard,
  renderPaneRow,
  renderPulse,
} from "./views_shared.js";

function taskPaneLookup(tasks) {
  const map = {};
  if (Array.isArray(tasks)) {
    for (const tk of tasks) {
      if (tk && tk.id && tk.pane) map[tk.id] = tk.pane;
    }
  }
  return map;
}

function pendingByPaneLookup(inbox) {
  const map = {};
  if (Array.isArray(inbox)) {
    for (const it of inbox) {
      if (it && it.status === "pending" && it.pane) {
        map[it.pane] = (map[it.pane] || 0) + 1;
      }
    }
  }
  return map;
}

function renderScopeCard(v, t, cx, s, childTasks, paneById, claimedPane, keyPrefix = "", allowDrag = false) {
  const isHc = s.pane && s.pane.startsWith("hc:");
  const isActive = s.state === "active";
  const isInactive = !isActive;
  const armed = isActive && v.confirmArchiveScopeId === s.id;
  const isDraggingThis = Boolean(v.treeDrag && v.treeDrag.kind === "scope" && v.treeDrag.pane === s.pane);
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
        .border_color(s.has_dialog ? (t.red || t.blocked || t.accent) : isInactive ? t.border : t.input)
        .when(isDraggingThis, (el) => el.opacity(0.55))
        .child(
          h_flex()
            .gap(5)
            .items_center()
            .when(allowDrag && isActive && Boolean(s.pane), (el) =>
              el.child(
                div()
                  .id(`${keyPrefix}sc-drag-${s.id}`)
                  .flex_none()
                  .w(20)
                  .h(22)
                  .flex()
                  .items_center()
                  .justify_center()
                  .rounded(4)
                  .text_size(11)
                  .text_color(t.dim)
                  .cursor_pointer()
                  .tooltip("Drag onto a coordinator to reparent")
                  .hover((st) => st.text_color(t.foreground).bg(t.background))
                  .on_mouse_down("left", (_e, cx) => {
                    cx.stop_propagation();
                    v.treeDrag = {
                      kind: "scope",
                      pane: s.pane,
                      name: s.name,
                      currentParent: s.owner || "",
                      subDepth: s.sub_depth || 0,
                    };
                    v.treeDropTarget = null;
                    cx.notify();
                  })
                  .child("⋮⋮")
              )
            )
            .child(
              div()
                .flex_none()
                .px(5)
                .py(1)
                .rounded(4)
                .bg(t.background)
                .text_color(isInactive ? t.dim : t.accent)
                .text_size(9.5)
                .font_semibold()
                .child(s.badge || (s.sub_depth >= 1 ? "LEAD" : "SCOPE"))
            )
            .child(div().flex_1().min_w(0).truncate().text_size(11.5).font_medium().text_color(isInactive ? t.muted : t.foreground).child(`${s.name} · ${s.harness || "agent"}`))
            .child(div().flex_none().text_size(10).text_color(t.dim).child(s.state))
        )
        .when(Boolean(s.last_progress), (el) => el.child(div().truncate().text_size(10.5).text_color(t.muted).child(s.last_progress)))
        .child(
          h_flex()
            .gap(5)
            .when(isHc, (el) =>
              el
                .child(btn(t, `${keyPrefix}sc-f-${s.id}`, "Focus", false, () => v.focusPaneTarget(s.pane)))
                .child(btn(t, `${keyPrefix}sc-p-${s.id}`, "Peek", false, () => v.peekPaneTarget(s.pane)))
            )
            .when(Boolean(s.note), (el) =>
              el.child(btn(t, `${keyPrefix}sc-n-${s.id}`, "Note", false, (cx) => v.openNotePreview(cx, s.note, `Note: ${s.name}`)))
            )
            .when(Boolean(s.pane), (el) =>
              el.child(btn(t, `${keyPrefix}sc-r-${s.id}`, "Screen", false, (cx) => v.openPanePreview(cx, fp)))
            )
            .child(
              btn(
                t,
                `${keyPrefix}sc-a-${s.id}`,
                armed ? "Confirm Detach" : isActive ? "Detach" : "Archive",
                armed ? "danger" : false,
                (cx) => {
                  if (isActive && v.confirmArchiveScopeId !== s.id) {
                    v.confirmArchiveScopeId = s.id;
                    cx.notify();
                    return;
                  }
                  v.confirmArchiveScopeId = null;
                  v.act(cx, {
                    apiPath: `/api/scopes/${encodeURIComponent(s.id)}/archive`,
                    body: {},
                    cliFallback: ["scope", "archive", s.id],
                    onSuccess: () => {
                      v.gcNotice = isActive ? `Detached scope ${s.name}` : `Archived scope ${s.name}`;
                    },
                  });
                }
              )
            )
            .when(armed, (el) =>
              el.child(
                btn(t, `${keyPrefix}sc-c-${s.id}`, "Cancel", false, (cx) => {
                  v.confirmArchiveScopeId = null;
                  cx.notify();
                })
              )
            )
        )
    )
    .when(childTasks.length > 0, (el) =>
      el.child(
        v_flex().pl(12).gap(3).children(
          childTasks.map((tk) => {
            if (tk.pane && claimedPane) claimedPane.add(tk.pane);
            const isTkHc = tk.pane && tk.pane.startsWith("hc:");
            const isCrash = tk.status === "failed" || tk.status === "exited";
            const statusColor = tk.status === "failed" ? (t.red || t.blocked || t.accent) : tk.status === "exited" ? (t.ansi3 || t.working || t.accent) : t.dim;
            return h_flex()
              .id(`${keyPrefix}tk-${s.id}-${tk.id}`)
              .px(7)
              .py(5)
              .gap(5)
              .items_center()
              .rounded(5)
              .bg(t.background)
              .border_1()
              .border_color(tk.has_dialog || tk.status === "failed" ? (t.red || t.blocked || t.accent) : t.border)
              .child(div().flex_1().min_w(0).truncate().text_size(10.5).text_color(t.foreground).child(`${tk.id}: ${tk.title}`))
              .child(div().flex_none().text_size(9.5).text_color(statusColor).child(tk.status))
              .when(isTkHc, (e2) =>
                e2
                  .child(btn(t, `${keyPrefix}tk-f-${s.id}-${tk.id}`, "Focus", false, () => v.focusPaneTarget(tk.pane)))
                  .child(btn(t, `${keyPrefix}tk-p-${s.id}-${tk.id}`, "Peek", false, () => v.peekPaneTarget(tk.pane)))
              )
              .when(isCrash, (e2) =>
                e2.child(
                  btn(t, `${keyPrefix}tk-a-${s.id}-${tk.id}`, "Archive", false, (cx) =>
                    v.act(cx, {
                      apiPath: `/api/tasks/${encodeURIComponent(tk.id)}/archive`,
                      body: {},
                      cliFallback: ["task", "archive", tk.id],
                      onSuccess: () => {
                        v.gcNotice = `Archived task ${tk.id}`;
                      },
                    })
                  )
                )
              );
          })
        )
      )
    );
}

function renderGcNotice(v, t, keyPrefix) {
  if (!v.gcNotice) return null;
  return h_flex()
    .id(`${keyPrefix}gc-notice`)
    .px(8)
    .py(5)
    .gap(6)
    .items_center()
    .rounded(6)
    .bg(t.raised)
    .border_1()
    .border_color(t.input)
    .child(div().flex_1().min_w(0).truncate().text_size(10.5).text_color(t.muted).child(v.gcNotice))
    .child(
      btn(t, `${keyPrefix}gc-notice-x`, "×", false, (cx) => {
        v.gcNotice = null;
        cx.notify();
      })
    );
}

function renderArchivedTasksSection(v, t, cx, archivedTasks, keyPrefix) {
  if (!archivedTasks || archivedTasks.length === 0) return null;
  const confirmAll = Boolean(v.confirmArchiveAllTasks);
  return v_flex()
    .gap(5)
    .child(
      h_flex()
        .items_center()
        .gap(5)
        .child(
          div()
            .id(`${keyPrefix}toggle-archived-tasks`)
            .flex_1()
            .min_w(0)
            .cursor_pointer()
            .on_click((_e, cx) => {
              v.showArchivedTasks = !v.showArchivedTasks;
              cx.notify();
            })
            .text_size(10)
            .font_semibold()
            .text_color(t.dim)
            .child(`${v.showArchivedTasks ? "▾" : "▸"} FINISHED (${archivedTasks.length})`)
        )
        .child(
          btn(
            t,
            `${keyPrefix}archive-all-btn`,
            confirmAll ? `Confirm (${archivedTasks.length})` : "Archive all",
            confirmAll ? "danger" : false,
            (cx) => {
              if (!v.confirmArchiveAllTasks) {
                v.confirmArchiveAllTasks = true;
                cx.notify();
                return;
              }
              v.confirmArchiveAllTasks = false;
              v.act(cx, {
                apiPath: "/api/tasks/archive-settled",
                body: {},
                cliFallback: ["task", "archive", "--settled"],
                onSuccess: (data, stdout) => {
                  const count = data && typeof data.count === "number" ? data.count : archivedTasks.length;
                  v.gcNotice = data ? `Archived ${count} finished task(s) · history in 'task ls --all'` : (stdout || "Archived finished tasks");
                },
              });
            }
          )
        )
        .when(confirmAll, (el) =>
          el.child(
            btn(t, `${keyPrefix}archive-all-cancel`, "Cancel", false, (cx) => {
              v.confirmArchiveAllTasks = false;
              cx.notify();
            })
          )
        )
    )
    .when(v.showArchivedTasks, (el) =>
      el.children(
        archivedTasks.map((tk) => {
          const age = shortAge(tk.ended || tk.started);
          return h_flex()
            .id(`${keyPrefix}atk-${tk.id}`)
            .px(8)
            .py(5)
            .gap(5)
            .items_center()
            .rounded(6)
            .bg(t.raised)
            .border_1()
            .border_color(t.border)
            .child(div().flex_1().min_w(0).truncate().text_size(10.5).text_color(t.muted).child(`${tk.id}: ${tk.title}`))
            .when(Boolean(age), (e2) => e2.child(div().flex_none().text_size(9.5).text_color(t.dim).child(age)))
            .child(div().flex_none().text_size(9.5).text_color(t.dim).child(tk.status))
            .child(
              btn(t, `${keyPrefix}atk-a-${tk.id}`, "Archive", false, (cx) =>
                v.act(cx, {
                  apiPath: `/api/tasks/${encodeURIComponent(tk.id)}/archive`,
                  body: {},
                  cliFallback: ["task", "archive", tk.id],
                  onSuccess: () => {
                    v.gcNotice = `Archived task ${tk.id}`;
                  },
                })
              )
            );
        })
      )
    );
}

function renderDroppedScopesSection(v, t, cx, droppedScopes, tasksByScopeId, paneById, claimedPane, keyPrefix) {
  if (!droppedScopes || droppedScopes.length === 0) return null;
  return v_flex()
    .gap(5)
    .child(
      h_flex()
        .id(`${keyPrefix}toggle-dropped`)
        .items_center()
        .gap(5)
        .cursor_pointer()
        .on_click((_e, cx) => {
          v.showDroppedScopes = !v.showDroppedScopes;
          cx.notify();
        })
        .child(
          div()
            .text_size(10)
            .font_semibold()
            .text_color(t.dim)
            .child(`${v.showDroppedScopes ? "▾" : "▸"} INACTIVE LEADS (${droppedScopes.length})`)
        )
    )
    .when(v.showDroppedScopes, (el) =>
      el.children(
        droppedScopes.map((s) =>
          renderScopeCard(v, t, cx, s, tasksByScopeId[s.id] || [], paneById, claimedPane, keyPrefix)
        )
      )
    );
}

function renderCoordNode(v, t, cx, c, paneById, claimedPane, claimedScopeIds, visited, tasksByScopeId, depth = 0, keyPrefix = "") {
  if (!c || !c.pane || visited.has(c.pane)) return null;
  visited.add(c.pane);
  claimedPane.add(c.pane);
  const offline = !(v.serverInfo && v.serverInfo.url);
  const isLead = Boolean(c.lead);
  const gold = t.ansi3 || t.working || t.accent;
  const teal = t.ansi6 || t.accent;
  const badgeColor = isLead ? gold : teal;
  const badgeText = isLead ? "★ LEAD" : "SUB-COORD";
  const displayName = v.coordDisplayName(c);
  const fp = paneById[c.pane] || { id: c.pane, harness: "coord", title: displayName, folder: c.project };
  const isStageHere = v.stageMode && v.stagePane === c.pane;
  const parentCoord = c.parent ? v.coordinators.find((x) => x && x.pane === c.parent) : null;
  const childCoords = v.coordinators.filter((x) => x && x.pane !== c.pane && x.parent === c.pane && !visited.has(x.pane));
  const childScopes = v.scopes.filter((s) => s && s.state === "active" && s.owner === c.pane && !claimedScopeIds.has(s.id));
  for (const s of childScopes) {
    claimedScopeIds.add(s.id);
    if (s.pane) claimedPane.add(s.pane);
  }

  const drag = v.treeDrag;
  const isDraggingThis = Boolean(drag && drag.kind === "coord" && drag.pane === c.pane);
  const canAcceptDrop = Boolean(
    drag &&
      c.pane !== drag.pane &&
      c.pane !== drag.currentParent &&
      !(drag.kind === "coord" && v.isDescendantCoord(c.pane, drag.pane))
  );
  const isDropHovered = canAcceptDrop && v.treeDropTarget === c.pane;

  return v_flex()
    .gap(5)
    .child(
      v_flex()
        .id(`${keyPrefix}mc-card-${depth}-${c.pane}`)
        .p(9)
        .gap(5)
        .rounded(8)
        .bg(isDropHovered ? withAlpha(badgeColor, "2c", t.raised) : withAlpha(badgeColor, isLead ? "16" : "10", t.raised))
        .border_1()
        .border_color(isDropHovered ? (t.done || t.accent) : badgeColor)
        .when(isDraggingThis, (el) => el.opacity(0.55))
        .when(canAcceptDrop, (el) =>
          el.on_hover((hovered, cx) => {
            if (hovered) {
              v.treeDropTarget = c.pane;
              cx.notify();
            } else if (v.treeDropTarget === c.pane) {
              v.treeDropTarget = null;
              cx.notify();
            }
          })
        )
        .child(
          h_flex()
            .gap(6)
            .items_center()
            .when(!isLead && (v.coordinators.length > 1 || Boolean(c.parent)), (el) =>
              el.child(
                div()
                  .id(`${keyPrefix}mc-drag-${depth}-${c.pane}`)
                  .flex_none()
                  .w(20)
                  .h(22)
                  .flex()
                  .items_center()
                  .justify_center()
                  .rounded(4)
                  .text_size(11)
                  .text_color(t.dim)
                  .cursor_pointer()
                  .tooltip("Drag onto a coordinator to reparent (or drop on Detach zone)")
                  .hover((st) => st.text_color(t.foreground).bg(t.background))
                  .on_mouse_down("left", (_e, cx) => {
                    cx.stop_propagation();
                    v.treeDrag = {
                      kind: "coord",
                      pane: c.pane,
                      name: displayName || c.pane,
                      currentParent: c.parent || "",
                    };
                    v.treeDropTarget = null;
                    cx.notify();
                  })
                  .child("⋮⋮")
              )
            )
            .child(div().flex_none().px(5).py(1).rounded(4).bg(badgeColor).text_size(9.5).font_semibold().text_color(t.background).child(badgeText))
            .child(div().flex_1().min_w(0).truncate().text_size(11.5).font_semibold().text_color(t.foreground).child(displayName && displayName !== c.pane ? `${displayName} · ${c.pane}` : c.pane))
            .when(isDropHovered, (el) =>
              el.child(
                div()
                  .flex_none()
                  .px(6)
                  .py(1)
                  .rounded(4)
                  .bg(t.done || t.accent)
                  .text_size(9)
                  .font_semibold()
                  .text_color(t.background)
                  .child("Drop → attach here")
              )
            )
            .when(!isDropHovered && c.pane.startsWith("hc:"), (el) => el.child(btn(t, `${keyPrefix}mc-f-${depth}-${c.pane}`, "→ Jump", isLead, () => v.focusPaneTarget(c.pane))))
        )
        .when(Boolean(c.project) || Boolean(c.parent), (el) =>
          el.child(
            div()
              .truncate()
              .text_size(10)
              .text_color(t.dim)
              .child([
                c.project ? shortPath(c.project) : "",
                c.parent ? `↑ ${parentCoord ? v.coordDisplayName(parentCoord) : c.parent}` : "",
              ].filter(Boolean).join(" · "))
          )
        )
        .child(
          h_flex()
            .gap(4)
            .flex_wrap()
            .child(btn(t, `${keyPrefix}mc-st-${depth}-${c.pane}`, isStageHere ? "Exit Stage" : "Stage", isStageHere, (cx) => v.toggleStageMode(cx, c.pane)))
            .child(btn(t, `${keyPrefix}mc-rl-${depth}-${c.pane}`, "Role…", false, () => v.openRolePicker(c.pane, c.project || fp.folder || "", displayName)))
            .when(c.pane.startsWith("hc:"), (el) =>
              el.child(btn(t, `${keyPrefix}mc-mv-${depth}-${c.pane}`, "Move…", false, () => v.openMoveSpacePicker(c.pane, c.project || fp.folder || "", displayName)))
            )
            .when(Boolean(c.note), (el) =>
              el.child(btn(t, `${keyPrefix}mc-n-${depth}-${c.pane}`, "Note", false, (cx) => v.openNotePreview(cx, c.note, `Note: ${displayName}`)))
            )
            .child(btn(t, `${keyPrefix}mc-r-${depth}-${c.pane}`, "Screen", false, (cx) => v.openPanePreview(cx, fp)))
            .when(Boolean(c.parent), (el) =>
              el.child(
                btn(
                  t,
                  `${keyPrefix}mc-dt-${depth}-${c.pane}`,
                  "Unlink",
                  false,
                  (cx) => v.act(cx, { apiPath: "/api/coordinators/toggle", body: { pane: c.pane, active: true, parent: "" } }),
                  offline
                ).tooltip("Unlink from parent coordinator (promote to root)")
              )
            )
        )
    )
    .when(childCoords.length > 0 || childScopes.length > 0, (el) =>
      el.child(
        v_flex()
          .ml(4)
          .pl(depth < 3 ? 8 : 4)
          .border_l_2()
          .border_color(withAlpha(badgeColor, "40", t.border))
          .gap(5)
          .children(childCoords.map((child) => renderCoordNode(v, t, cx, child, paneById, claimedPane, claimedScopeIds, visited, tasksByScopeId, depth + 1, keyPrefix)).filter(Boolean))
          .children(
            childScopes.map((s) => renderScopeCard(v, t, cx, s, tasksByScopeId[s.id] || [], paneById, claimedPane, keyPrefix, v.coordinators.length > 1))
          )
      )
    );
}

function renderFleetTree(v, t, cx, allPanes, opts = {}) {
  const includeOthers = opts.includeOtherPanes !== false;
  const skipFocusedSingleCoord = Boolean(opts.skipFocusedSingleCoord);
  const keyPrefix = opts.keyPrefix || "";
  const { focusedHc } = v.focusedPaneContext();
  const { activeScopes, droppedScopes, tasksByScopeId } = partitionScopeTasks(v.scopes, v.tasks);
  const paneById = {};
  for (const p of allPanes) paneById[p.id] = p;
  const claimedPane = new Set();
  const claimedScopeIds = new Set();
  const visited = new Set();
  const sections = [];

  const onlyOneAndFocused =
    skipFocusedSingleCoord &&
    v.coordinators.length === 1 &&
    Boolean(focusedHc) &&
    v.coordinators[0]?.pane === focusedHc;

  if (onlyOneAndFocused) {
    const primary = v.coordinators[0];
    if (primary && primary.pane) {
      claimedPane.add(primary.pane);
      visited.add(primary.pane);
      const childScopes = activeScopes.filter((s) => s.owner === primary.pane);
      if (childScopes.length > 0) {
        sections.push(
          v_flex()
            .gap(6)
            .child(div().text_size(10.5).font_semibold().text_color(t.muted).child(`DELEGATION TREE (${childScopes.length})`))
            .children(
              childScopes.map((s) => {
                claimedScopeIds.add(s.id);
                if (s.pane) claimedPane.add(s.pane);
                return renderScopeCard(v, t, cx, s, tasksByScopeId[s.id] || [], paneById, claimedPane, keyPrefix, v.coordinators.length > 1);
              })
            )
        );
      }
    }
  } else if (v.coordinators.length > 0) {
    const coordPaneSet = new Set(v.coordinators.map((c) => c && c.pane).filter(Boolean));
    const roots = v.coordinators.filter((c) => c && c.pane && (!c.parent || !coordPaneSet.has(c.parent)));
    const nodes = [];
    for (const r of roots) {
      const node = renderCoordNode(v, t, cx, r, paneById, claimedPane, claimedScopeIds, visited, tasksByScopeId, 0, keyPrefix);
      if (node) nodes.push(node);
    }
    for (const c of v.coordinators) {
      if (c && c.pane && !visited.has(c.pane)) {
        const node = renderCoordNode(v, t, cx, c, paneById, claimedPane, claimedScopeIds, visited, tasksByScopeId, 0, keyPrefix);
        if (node) nodes.push(node);
      }
    }
    if (nodes.length > 0) {
      const gold = t.ansi3 || t.working || t.accent;
      const drag = v.treeDrag;
      const rootDropActive = Boolean(drag && drag.kind === "coord" && drag.currentParent);
      const rootDropZone = (pos, label) => {
        const targetKey = `__root_${pos}__`;
        const hoveredNow = rootDropActive && v.treeDropTarget === targetKey;
        return div()
          .id(`${keyPrefix}drop-root-${pos}`)
          .p(8)
          .rounded(7)
          .border_1()
          .border_color(hoveredNow ? (t.done || t.accent) : t.input)
          .bg(hoveredNow ? withAlpha(t.done || t.accent, "24", t.raised) : t.raised)
          .text_size(10.5)
          .font_semibold()
          .text_color(hoveredNow ? (t.done || t.accent) : t.muted)
          .on_hover((hovered, cx) => {
            if (hovered) {
              v.treeDropTarget = targetKey;
              cx.notify();
            } else if (v.treeDropTarget === targetKey) {
              v.treeDropTarget = null;
              cx.notify();
            }
          })
          .child(label);
      };
      const topHovered = rootDropActive && v.treeDropTarget === "__root_top__";
      const headerRow = rootDropActive
        ? h_flex()
            .id(`${keyPrefix}drop-root-top`)
            .min_h(24)
            .px(7)
            .gap(6)
            .items_center()
            .rounded(6)
            .border_1()
            .border_color(topHovered ? (t.done || t.accent) : t.input)
            .bg(topHovered ? withAlpha(t.done || t.accent, "24", t.raised) : t.raised)
            .on_hover((hovered, cx) => {
              if (hovered) {
                v.treeDropTarget = "__root_top__";
                cx.notify();
              } else if (v.treeDropTarget === "__root_top__") {
                v.treeDropTarget = null;
                cx.notify();
              }
            })
            .child(
              div()
                .flex_1()
                .min_w(0)
                .truncate()
                .text_size(10.5)
                .font_semibold()
                .text_color(topHovered ? (t.done || t.accent) : t.muted)
                .child("↑ Drop here to Detach to Root")
            )
            .child(
              btn(t, `${keyPrefix}drag-cancel`, "Cancel", false, (cx) => {
                v.treeDrag = null;
                v.treeDropTarget = null;
                cx.notify();
              })
            )
        : h_flex()
            .min_h(24)
            .gap(6)
            .items_center()
            .child(div().flex_1().text_size(10.5).font_semibold().text_color(gold).child(`ROUTING TREE (${v.coordinators.length})`))
            .when(Boolean(drag), (el) =>
              el
                .child(div().min_w(0).truncate().text_size(9.5).text_color(t.muted).child(`Dragging ${drag.name || drag.pane}`))
                .child(
                  btn(t, `${keyPrefix}drag-cancel`, "Cancel", false, (cx) => {
                    v.treeDrag = null;
                    v.treeDropTarget = null;
                    cx.notify();
                  })
                )
            );
      sections.push(
        v_flex()
          .gap(6)
          .child(headerRow)
          .children(nodes)
          .when(rootDropActive, (el) => el.child(rootDropZone("bottom", "↓ Drop here to Detach to Root")))
      );
    }
  }

  const orphanScopes = activeScopes.filter((s) => !claimedScopeIds.has(s.id));
  if (orphanScopes.length > 0) {
    sections.push(
      v_flex()
        .gap(6)
        .child(div().text_size(10.5).font_semibold().text_color(t.muted).child(`AREA LEADS (${orphanScopes.length})`))
        .children(
          orphanScopes.map((s) => {
            claimedScopeIds.add(s.id);
            if (s.pane) claimedPane.add(s.pane);
            return renderScopeCard(v, t, cx, s, tasksByScopeId[s.id] || [], paneById, claimedPane, keyPrefix, v.coordinators.length > 1);
          })
        )
    );
  }

  const droppedEl = renderDroppedScopesSection(v, t, cx, droppedScopes, tasksByScopeId, paneById, claimedPane, `${keyPrefix}ft-`);
  if (droppedEl) {
    sections.push(droppedEl);
  }

  const otherPanes = includeOthers ? allPanes.filter((p) => !claimedPane.has(p.id)) : [];
  if (otherPanes.length > 0) {
    sections.push(
      v_flex()
        .gap(5)
        .child(div().text_size(10.5).font_semibold().text_color(t.dim).child(`OTHER PANES (${otherPanes.length})`))
        .children(otherPanes.map((fp) => renderPaneRow(v, t, cx, fp, { keyPrefix: `${keyPrefix}oth-` })))
    );
  }

  if (sections.length === 0) {
    return div().p(12).text_size(11.5).text_color(t.dim).child("No active coordinators, scopes, or panes found.");
  }
  return v_flex().gap(10).children(sections);
}

function renderBoardComposer(v, t, cx, opts = {}) {
  if (!v.showBoardForm) return null;
  const idPrefix = opts.idPrefix || "bfm-";
  const wide = Boolean(opts.wide);
  const risks = ["low", "medium", "high"];
  const hasTitle = Boolean((v.boardTitleText || "").trim());
  const hasOracle = Boolean((v.boardOracleText || "").trim());
  const hasProject = Boolean((v.boardProjectText || "").trim());
  const canPost = hasTitle && hasOracle && hasProject && !v.boardPosting;

  const field = (label, inputState) =>
    v_flex()
      .flex_1()
      .min_w(0)
      .gap(2)
      .child(div().text_size(9.5).text_color(t.dim).child(label))
      .child(
        Input.new(inputState)
          .h(26)
          .px(8)
          .rounded(5)
          .border_1()
          .border_color(t.input)
          .bg(t.background)
          .text_size(11.5)
          .text_color(t.foreground)
      );

  const titleField = field("TITLE *", v.boardTitleInput);
  const oracleField = field("ORACLE CMD *", v.boardOracleInput);
  const projectField = field("PROJECT *", v.boardProjectInput);
  const pathsField = field("PATHS (comma-separated)", v.boardPathsInput);
  const specField = field("SPEC NOTES (optional)", v.boardSpecInput);

  const riskRow = h_flex()
    .gap(4)
    .items_center()
    .flex_wrap()
    .child(div().text_size(9.5).text_color(t.dim).child("RISK:"))
    .children(
      risks.map((rk) => btn(t, `${idPrefix}rk-${rk}`, rk.toUpperCase(), v.boardRisk === rk, (cx) => {
        v.boardRisk = rk;
        cx.notify();
      }))
    )
    .child(div().flex_1())
    .child(
      btn(t, `${idPrefix}cancel`, "Cancel", false, (cx) => {
        v.showBoardForm = false;
        cx.notify();
      })
    )
    .child(btn(t, `${idPrefix}submit`, v.boardPosting ? "Posting..." : "Post Spec", true, (cx) => v.submitBoardPost(cx), !canPost));

  return v_flex()
    .id(`${idPrefix}composer`)
    .p(9)
    .gap(6)
    .rounded(8)
    .bg(t.raised)
    .border_1()
    .border_color(t.accent)
    .when(wide, (el) =>
      el
        .child(h_flex().gap(8).child(titleField).child(oracleField))
        .child(h_flex().gap(8).child(projectField).child(pathsField))
        .child(specField)
    )
    .when(!wide, (el) =>
      el.child(titleField).child(oracleField).child(projectField).child(pathsField).child(specField)
    )
    .when(!canPost && !v.boardPosting, (el) =>
      el.child(div().text_size(9.5).text_color(t.dim).child("Requires title, oracle command, and project folder."))
    )
    .child(riskRow);
}

function renderBoardCard(v, t, cx, it, taskPanes, opts = {}) {
  const idPrefix = opts.idPrefix || "bd-";
  const rc = riskColors(it.risk || "low", t);
  const stColor = boardStatusColor(it.status, t);
  const expanded = v.expandedBoard.has(it.id);
  const ownerPane = resolveClaimPane(it, taskPanes, v.inbox);
  const isOwnerHc = ownerPane && ownerPane.startsWith("hc:");
  const hasLiveClaim = Boolean(it.claim);
  const lastClaim = !hasLiveClaim && it.status !== "open" ? it.last_claim : null;
  const urg = hasLiveClaim ? ttlUrgency(it.claim) : "";
  const ttl = hasLiveClaim ? ttlText(it.claim) : "";
  const needsAttn = it.status === "needs-human" || it.status === "failed" || urg === "expired";
  const linkedAsk = it.ask_id ? v.inbox.find((x) => x && x.id === it.ask_id) : null;
  const isLiveStatus = it.status === "claimed";
  const isConfirming = v.confirmReleaseId === it.id;

  const card = v_flex()
    .id(`${idPrefix}card-${it.id}`)
    .p(opts.compact ? 8 : 9)
    .gap(4)
    .rounded(8)
    .bg(t.raised)
    .border_1()
    .border_color(needsAttn ? (t.red || t.blocked || t.accent) : expanded ? t.accent : t.input)
    .child(
      h_flex()
        .gap(4)
        .items_center()
        .flex_wrap()
        .child(pill(`${idPrefix}st-${it.id}`, it.status || "open", stColor, withAlpha(stColor, "22", t.background), 9, true))
        .child(pill(`${idPrefix}rk-${it.id}`, (it.risk || "low").toUpperCase(), rc.fg, rc.bg, 9, true))
        .when(Boolean(ttl), (el) => {
          const ttlColor = urg === "expired" ? (t.red || t.blocked || t.accent) : urg === "urgent" ? (t.ansi3 || t.working || t.accent) : t.muted;
          return el.child(pill(`${idPrefix}ttl-${it.id}`, ttl, ttlColor, withAlpha(ttlColor, "20", t.background), 9, true));
        })
        .when(Boolean(it.ask_id && linkedAsk), (el) => {
          const askColor = linkedAsk.status === "pending" ? (t.red || t.blocked || t.accent) : (t.ansi6 || t.accent);
          return el.child(
            pill(`${idPrefix}ask-${it.id}`, `Ask ${it.ask_id}`, askColor, withAlpha(askColor, "22", t.background), 9, true)
              .cursor_pointer()
              .on_click((_e, cx) => {
                cx.stop_propagation();
                v.focusLinkedAsk(cx, it.ask_id);
              })
          );
        })
        .when(Boolean(it.ask_id && !linkedAsk), (el) =>
          el.child(pill(`${idPrefix}ask-res-${it.id}`, `Ask ${it.ask_id} · resolved`, t.dim, t.background, 9, false))
        )
        .child(div().flex_1())
        .child(div().text_size(9.5).text_color(t.dim).child(it.id))
    )
    .child(div().text_size(opts.compact ? 11.5 : 12).font_semibold().text_color(t.foreground).child(it.title))
    .child(div().truncate().text_size(10).text_color(t.muted).child(`oracle: ${it.oracle}`));

  if (hasLiveClaim) {
    card.child(
      h_flex()
        .gap(5)
        .items_center()
        .child(
          div()
            .flex_1()
            .min_w(0)
            .truncate()
            .text_size(10)
            .text_color(urg === "expired" ? (t.red || t.blocked || t.accent) : (t.working || t.accent))
            .child(`claimed by ${it.claim.owner_name || it.claim.owner}${ttl ? ` (${ttl})` : ""}`)
        )
        .when(isOwnerHc, (el) =>
          el
            .child(btn(t, `${idPrefix}ow-f-${it.id}`, "Focus", false, () => v.focusPaneTarget(ownerPane)))
            .child(btn(t, `${idPrefix}ow-p-${it.id}`, "Peek", false, () => v.peekPaneTarget(ownerPane)))
        )
    );
  } else if (lastClaim || isOwnerHc) {
    const lastLabel = lastClaim ? `last worker: ${lastClaim.owner_name || lastClaim.owner}` : `pane: ${ownerPane}`;
    card.child(
      h_flex()
        .gap(5)
        .items_center()
        .child(div().flex_1().min_w(0).truncate().text_size(10).text_color(t.dim).child(lastLabel))
        .when(isOwnerHc, (el) =>
          el
            .child(btn(t, `${idPrefix}ow-f-${it.id}`, "Focus", false, () => v.focusPaneTarget(ownerPane)))
            .child(btn(t, `${idPrefix}ow-p-${it.id}`, "Peek", false, () => v.peekPaneTarget(ownerPane)))
        )
    );
  }

  if (expanded) {
    if (it.project) {
      card.child(div().text_size(10).text_color(t.dim).child(`project: ${shortPath(it.project)}`));
    }
    if (it.spec) {
      card.child(div().p(6).rounded(5).bg(t.background).text_size(10.5).text_color(t.muted).child(it.spec));
    }
    if (it.paths && it.paths.length > 0) {
      card.child(div().text_size(10).text_color(t.dim).child(`paths: ${it.paths.join(", ")}`));
    }
    if (it.summary) {
      card.child(div().text_size(10).text_color(t.muted).child(`summary: ${it.summary}`));
    }
    if (it.evidence) {
      card.child(div().p(6).rounded(5).bg(t.background).text_size(10).text_color(t.done || t.accent).child(`evidence: ${it.evidence}`));
    }
  } else if ((it.status === "verify" || it.status === "needs-human") && (it.summary || it.evidence)) {
    card.child(div().truncate().text_size(10).text_color(t.done || t.muted).child(it.evidence || it.summary));
  }

  const actions = h_flex().pt(2).gap(5).flex_wrap();
  actions.child(
    btn(t, `${idPrefix}exp-${it.id}`, expanded ? "Less" : "Details", false, (cx) => {
      if (expanded) v.expandedBoard.delete(it.id);
      else v.expandedBoard.add(it.id);
      cx.notify();
    })
  );
  if (isLiveStatus) {
    if (isConfirming) {
      actions.child(
        btn(t, `${idPrefix}rel-ok-${it.id}`, "Confirm Force?", "danger", (cx) => {
          v.confirmReleaseId = null;
          v.act(cx, {
            apiPath: `/api/board/${encodeURIComponent(it.id)}/release`,
            body: { status: "open", force: true },
            cliFallback: ["board", "release", it.id, "--status", "open", "--force"],
          });
        })
      );
      actions.child(
        btn(t, `${idPrefix}rel-no-${it.id}`, "Cancel", false, (cx) => {
          v.confirmReleaseId = null;
          cx.notify();
        })
      );
    } else {
      actions.child(
        btn(t, `${idPrefix}rel-${it.id}`, "Force release", false, (cx) => {
          v.confirmReleaseId = it.id;
          cx.notify();
        })
      );
    }
  } else if (it.status === "verify" || it.status === "needs-human" || it.status === "failed") {
    actions.child(
      btn(t, `${idPrefix}reopen-${it.id}`, "Reopen", false, (cx) =>
        v.act(cx, {
          apiPath: `/api/board/${encodeURIComponent(it.id)}/release`,
          body: { status: "open", force: true },
          cliFallback: ["board", "release", it.id, "--status", "open", "--force"],
        })
      )
    );
  }
  if (it.status === "verify" || it.status === "needs-human") {
    actions.child(
      btn(t, `${idPrefix}done-${it.id}`, "Mark Done", true, (cx) =>
        v.act(cx, {
          apiPath: `/api/board/${encodeURIComponent(it.id)}/release`,
          body: { status: "done", force: true },
          cliFallback: ["board", "release", it.id, "--status", "done", "--force"],
        })
      )
    );
  }
  card.child(actions);
  return card;
}

export function renderOpsSidebar(v, t, cx) {
  const claimByPane = v.claimByPaneMap();
  const pendingByPane = pendingByPaneLookup(v.inbox);
  const allPanes = sortPanesByUrgency(v.mergedFleet(), claimByPane, pendingByPane);
  const paneById = {};
  for (const p of allPanes) paneById[p.id] = p;
  const { activeScopes, droppedScopes, tasksByScopeId, orphanTasks, archivedTasks } = partitionScopeTasks(v.scopes, v.tasks);
  const hasActiveScopesOrTasks = activeScopes.length > 0 || orphanTasks.length > 0;
  const noteCard = renderNoteCard(v, t);
  const gcNoticeEl = renderGcNotice(v, t, "ops-");
  const archivedEl = renderArchivedTasksSection(v, t, cx, archivedTasks, "ops-ar-");
  const offline = !(v.serverInfo && v.serverInfo.url);
  const { focusedHc } = v.focusedPaneContext();
  const targetFolder = (allPanes.find((p) => p.id === focusedHc)?.folder) || "";
  const targetName = targetFolder ? shortPath(targetFolder).replace(/\/+$/, "").split("/").pop() : "";
  const droppedEl = renderDroppedScopesSection(v, t, cx, droppedScopes, tasksByScopeId, paneById, null, "ops-dr-");

  return v_flex()
    .gap(8)
    .when(Boolean(gcNoticeEl), (el) => el.child(gcNoticeEl))
    .when(Boolean(noteCard), (el) => el.child(noteCard))
    .when(hasActiveScopesOrTasks, (el) =>
      el.child(
        v_flex()
          .gap(5)
          .child(div().text_size(10.5).font_semibold().text_color(t.muted).child(`ACTIVE SCOPES & TASKS (${activeScopes.length + orphanTasks.length})`))
          .children(
            activeScopes.map((s) => renderScopeCard(v, t, cx, s, tasksByScopeId[s.id] || [], paneById, null, "ops-"))
          )
          .children(
            orphanTasks.map((tk) => {
              const isTkHc = tk.pane && tk.pane.startsWith("hc:");
              const isCrash = tk.status === "failed" || tk.status === "exited";
              const statusColor = tk.status === "failed" ? (t.red || t.blocked || t.accent) : tk.status === "exited" ? (t.ansi3 || t.working || t.accent) : t.dim;
              return h_flex()
                .id(`ops-otk-${tk.id}`)
                .px(8)
                .py(5)
                .gap(5)
                .items_center()
                .rounded(6)
                .bg(t.raised)
                .border_1()
                .border_color(tk.has_dialog || tk.status === "failed" ? (t.red || t.blocked || t.accent) : t.border)
                .child(div().flex_1().min_w(0).truncate().text_size(10.5).text_color(t.foreground).child(`${tk.id}: ${tk.title}`))
                .child(div().flex_none().text_size(9.5).text_color(statusColor).child(tk.status))
                .when(isTkHc, (e2) =>
                  e2
                    .child(btn(t, `ops-otk-f-${tk.id}`, "Focus", false, () => v.focusPaneTarget(tk.pane)))
                    .child(btn(t, `ops-otk-p-${tk.id}`, "Peek", false, () => v.peekPaneTarget(tk.pane)))
                )
                .when(isCrash, (e2) =>
                  e2.child(
                    btn(t, `ops-otk-a-${tk.id}`, "Archive", false, (cx) =>
                      v.act(cx, {
                        apiPath: `/api/tasks/${encodeURIComponent(tk.id)}/archive`,
                        body: {},
                        cliFallback: ["task", "archive", tk.id],
                        onSuccess: () => {
                          v.gcNotice = `Archived task ${tk.id}`;
                        },
                      })
                    )
                  )
                );
            })
          )
      )
    )
    .when(Boolean(archivedEl), (el) => el.child(archivedEl))
    .when(Boolean(droppedEl), (el) => el.child(droppedEl))
    .child(
      v_flex()
        .gap(5)
        .child(div().text_size(10.5).font_semibold().text_color(t.dim).child(`PANES (${allPanes.length})`))
        .when(allPanes.length === 0, (e2) => e2.child(div().text_size(11).text_color(t.dim).child("No active panes reported yet.")))
        .children(allPanes.map((fp) => renderPaneRow(v, t, cx, fp, { keyPrefix: "ops-", compact: true, showCoordToggle: false })))
    )
    .when(Boolean(v.previewPane), (el) => el.child(renderPreviewDrawer(v, t, cx, { idPrefix: "ops-pv" })))
    .child(
      h_flex()
        .pt(2)
        .gap(5)
        .items_center()
        .child(btn(t, "ops-open-deck", "↗ Open Ops Deck", false, () => v.openWorkspaceTab("ops")))
        .child(btn(t, "ops-gc-btn", "GC", false, (cx) => v.runGC(cx)))
        .child(div().flex_1())
        .when(v.coordinators.length === 0 && Boolean(focusedHc), (el) =>
          el.child(
            btn(
              t,
              "ops-start-lead",
              "Start Lead Router",
              false,
              (cx) =>
                v.act(cx, {
                  apiPath: "/api/coordinators/toggle",
                  body: { pane: focusedHc, active: true, lead: true, name: targetName, project: targetFolder },
                }),
              offline
            )
          )
        )
    );
}

export function renderRouterSidebar(v, t, cx) {
  const allPanes = v.mergedFleet();
  const { activeScopes, droppedScopes } = partitionScopeTasks(v.scopes, v.tasks);
  const hasHierarchy = v.coordinators.length > 0 || activeScopes.length > 0 || droppedScopes.length > 0;
  const expandOthers = v.showOtherPanes || !hasHierarchy;
  const claimedPane = new Set();
  for (const c of v.coordinators) if (c && c.pane) claimedPane.add(c.pane);
  for (const s of activeScopes) if (s.pane) claimedPane.add(s.pane);
  for (const tk of v.tasks) if (tk && tk.pane) claimedPane.add(tk.pane);
  const otherPanes = allPanes.filter((p) => !claimedPane.has(p.id));
  const noteCard = renderNoteCard(v, t);

  return v_flex()
    .gap(8)
    .child(renderCoordCard(v, t, cx, { wide: false, idPrefix: "rt-" }))
    .when(Boolean(noteCard), (el) => el.child(noteCard))
    .when(hasHierarchy, (el) =>
      el.child(renderFleetTree(v, t, cx, allPanes, { includeOtherPanes: false, skipFocusedSingleCoord: true, keyPrefix: "rt-" }))
    )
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
                v.showOtherPanes = !v.showOtherPanes;
                cx.notify();
              })
              .child(div().text_size(10.5).font_semibold().text_color(t.dim).child(`${expandOthers ? "▾" : "▸"} OTHER PANES (${otherPanes.length})`))
          )
          .when(expandOthers, (e2) => e2.children(otherPanes.map((fp) => renderPaneRow(v, t, cx, fp, { keyPrefix: "rt-oth-" }))))
      )
    )
    .when(!hasHierarchy, (el) =>
      el.child(
        v_flex()
          .gap(5)
          .child(div().text_size(10.5).font_semibold().text_color(t.dim).child(`PANES (${allPanes.length})`))
          .children(allPanes.map((fp) => renderPaneRow(v, t, cx, fp, { keyPrefix: "rt-all-" })))
      )
    )
    .when(Boolean(v.previewPane), (el) => el.child(renderPreviewDrawer(v, t, cx, { idPrefix: "rt-pv" })))
    .child(
      h_flex()
        .pt(2)
        .gap(5)
        .child(btn(t, "rt-open-cockpit", "↗ Open Router Cockpit", false, () => v.openWorkspaceTab("router")))
    );
}

export function renderFactorySidebar(v, t, cx) {
  const counts = boardStatusCounts(v.board);
  const taskPanes = taskPaneLookup(v.tasks);
  const filters = [
    { id: "all", label: `All (${counts.total})` },
    { id: "open", label: counts.open > 0 ? `Open (${counts.open})` : "Open" },
    { id: "claimed", label: counts.claimed > 0 ? `Claimed (${counts.claimed})` : "Claimed" },
    { id: "verify", label: counts.verify > 0 ? `Verify (${counts.verify})` : "Verify" },
    { id: "needs-human", label: counts.needsHuman > 0 ? `Needs Human (${counts.needsHuman})` : "Needs Human" },
    { id: "failed", label: counts.failed > 0 ? `Failed (${counts.failed})` : "Failed" },
    { id: "done", label: counts.done > 0 ? `Done (${counts.done})` : "Done" },
  ];
  const filtered = v.boardFilter === "all"
    ? v.board
    : v.board.filter((x) => x && x.status === v.boardFilter);

  const composer = renderBoardComposer(v, t, cx, { idPrefix: "bfm-", wide: false });

  return v_flex()
    .gap(8)
    .child(
      h_flex()
        .gap(5)
        .items_center()
        .child(div().flex_1().text_size(10.5).font_semibold().text_color(t.muted).child(`FACTORY BOARD (${counts.total})`))
        .child(
          btn(t, "bd-toggle-form", v.showBoardForm ? "Close" : "+ Post Spec", !v.showBoardForm, (cx) => {
            if (v.showBoardForm) {
              v.showBoardForm = false;
              cx.notify();
            } else {
              v.openBoardForm(cx);
            }
          })
        )
    )
    .when(Boolean(composer), (el) => el.child(composer))
    .child(
      h_flex().gap(4).flex_wrap().children(
        filters.map((f) =>
          btn(t, `bf-${f.id}`, f.label, v.boardFilter === f.id, (cx) => {
            v.boardFilter = f.id;
            cx.notify();
          })
        )
      )
    )
    .when(filtered.length === 0, (el) =>
      el.child(
        div()
          .p(12)
          .rounded(7)
          .bg(t.raised)
          .border_1()
          .border_color(t.border)
          .text_size(11)
          .text_color(t.dim)
          .child("No specs match this filter. Click \"+ Post Spec\" or run harness-ops board post.")
      )
    )
    .children(filtered.map((it) => renderBoardCard(v, t, cx, it, taskPanes, { idPrefix: "bd-" })))
    .child(
      h_flex()
        .pt(2)
        .gap(5)
        .child(btn(t, "bd-open-board", "↗ Open Factory Board", false, () => v.openWorkspaceTab("factory")))
    );
}

function renderTwoColPanes(v, t, cx, paneList, keyPrefix) {
  const rows = [];
  for (let i = 0; i < paneList.length; i += 2) {
    const pair = paneList.slice(i, i + 2);
    rows.push(
      h_flex()
        .gap(8)
        .children(pair.map((fp) => div().flex_1().min_w(0).child(renderPaneRow(v, t, cx, fp, { keyPrefix }))))
        .when(pair.length === 1, (el) => el.child(div().flex_1()))
    );
  }
  return rows;
}

function renderOpsWorkspace(v, t, cx) {
  const claimByPane = v.claimByPaneMap();
  const pendingByPane = pendingByPaneLookup(v.inbox);
  const allPanes = sortPanesByUrgency(v.mergedFleet(), claimByPane, pendingByPane);
  const paneById = {};
  for (const p of allPanes) paneById[p.id] = p;
  const noteCard = renderNoteCard(v, t);
  const gcNoticeEl = renderGcNotice(v, t, "opsw-");
  const { activeScopes, droppedScopes, tasksByScopeId, orphanTasks, archivedTasks } = partitionScopeTasks(v.scopes, v.tasks);
  const archivedEl = renderArchivedTasksSection(v, t, cx, archivedTasks, "opsw-ar-");
  const droppedEl = renderDroppedScopesSection(v, t, cx, droppedScopes, tasksByScopeId, paneById, null, "opsw-dr-");

  return h_flex()
    .flex_1()
    .min_h(0)
    .items_stretch()
    .gap(12)
    .child(
      div()
        .id("ops-ws-left")
        .flex_1()
        .min_w(0)
        .min_h(0)
        .overflow_y_scrollbar()
        .child(
          v_flex()
            .gap(10)
            .child(renderFocusedContextCard(v, t, cx, { wide: true, idPrefix: "ops-ws-fc-" }))
            .when(Boolean(gcNoticeEl), (el) => el.child(gcNoticeEl))
            .when(Boolean(noteCard), (el) => el.child(noteCard))
            .when(activeScopes.length > 0 || orphanTasks.length > 0, (el) =>
              el.child(
                v_flex()
                  .gap(6)
                  .child(
                    h_flex()
                      .items_center()
                      .gap(6)
                      .child(div().flex_1().text_size(10.5).font_semibold().text_color(t.muted).child(`ACTIVE SCOPES & TASKS (${activeScopes.length + orphanTasks.length})`))
                      .child(btn(t, "opsw-gc-btn", "GC", false, (cx) => v.runGC(cx)))
                  )
                  .children(
                    activeScopes.map((s) => renderScopeCard(v, t, cx, s, tasksByScopeId[s.id] || [], paneById, null, "opsw-"))
                  )
                  .children(
                    orphanTasks.map((tk) => {
                      const isCrash = tk.status === "failed" || tk.status === "exited";
                      const statusColor = tk.status === "failed" ? (t.red || t.blocked || t.accent) : tk.status === "exited" ? (t.ansi3 || t.working || t.accent) : t.dim;
                      return h_flex()
                        .id(`opsw-otk-${tk.id}`)
                        .px(8)
                        .py(6)
                        .gap(6)
                        .items_center()
                        .rounded(6)
                        .bg(t.raised)
                        .border_1()
                        .border_color(tk.has_dialog || tk.status === "failed" ? (t.red || t.blocked || t.accent) : t.border)
                        .child(div().flex_1().min_w(0).truncate().text_size(11).text_color(t.foreground).child(`${tk.id}: ${tk.title}`))
                        .child(div().flex_none().text_size(10).text_color(statusColor).child(tk.status))
                        .when(Boolean(tk.pane && tk.pane.startsWith("hc:")), (e2) =>
                          e2
                            .child(btn(t, `opsw-otk-f-${tk.id}`, "Focus", false, () => v.focusPaneTarget(tk.pane)))
                            .child(btn(t, `opsw-otk-p-${tk.id}`, "Peek", false, () => v.peekPaneTarget(tk.pane)))
                        )
                        .when(isCrash, (e2) =>
                          e2.child(
                            btn(t, `opsw-otk-a-${tk.id}`, "Archive", false, (cx) =>
                              v.act(cx, {
                                apiPath: `/api/tasks/${encodeURIComponent(tk.id)}/archive`,
                                body: {},
                                cliFallback: ["task", "archive", tk.id],
                                onSuccess: () => {
                                  v.gcNotice = `Archived task ${tk.id}`;
                                },
                              })
                            )
                          )
                        );
                    })
                  )
              )
            )
            .when(Boolean(archivedEl), (el) => el.child(archivedEl))
            .when(Boolean(droppedEl), (el) => el.child(droppedEl))
            .child(
              h_flex()
                .items_center()
                .gap(6)
                .child(div().flex_1().text_size(10.5).font_semibold().text_color(t.dim).child(`ALL PANES (${allPanes.length})`))
                .when(activeScopes.length === 0 && orphanTasks.length === 0, (el) =>
                  el.child(btn(t, "opsw-gc-btn-alt", "GC", false, (cx) => v.runGC(cx)))
                )
            )
            .when(allPanes.length === 0, (el) => el.child(div().p(12).text_size(11.5).text_color(t.dim).child("No active panes reported yet.")))
            .children(renderTwoColPanes(v, t, cx, allPanes, "opsw-p-"))
        )
    )
    .child(
      div()
        .id("ops-ws-right")
        .w(340)
        .flex_none()
        .min_h(0)
        .overflow_y_scrollbar()
        .child(
          v_flex()
            .gap(10)
            .child(renderAttentionStrip(v, t, cx, { idPrefix: "opsw-a-" }))
            .when(Boolean(v.previewPane), (el) => el.child(renderPreviewDrawer(v, t, cx, { idPrefix: "opsw-pv", wide: true })))
            .when(!v.previewPane, (el) =>
              el.child(
                div()
                  .p(12)
                  .rounded(8)
                  .bg(t.raised)
                  .border_1()
                  .border_color(t.border)
                  .text_size(11)
                  .text_color(t.dim)
                  .child("Click any pane card to inspect its live screen and send a quick message.")
              )
            )
        )
    );
}

function renderRouterWorkspace(v, t, cx) {
  const allPanes = v.mergedFleet();
  const { activeScopes, droppedScopes } = partitionScopeTasks(v.scopes, v.tasks);
  const claimedPane = new Set();
  for (const c of v.coordinators) if (c && c.pane) claimedPane.add(c.pane);
  for (const s of activeScopes) if (s.pane) claimedPane.add(s.pane);
  for (const tk of v.tasks) if (tk && tk.pane) claimedPane.add(tk.pane);
  const noteCard = renderNoteCard(v, t);
  const hasHierarchy = v.coordinators.length > 0 || activeScopes.length > 0 || droppedScopes.length > 0;
  const otherPanes = allPanes.filter((p) => !claimedPane.has(p.id));

  return v_flex()
    .flex_1()
    .min_h(0)
    .gap(10)
    .child(renderCoordCard(v, t, cx, { wide: true, idPrefix: "rc-" }))
    .child(
      h_flex()
        .flex_1()
        .min_h(0)
        .items_stretch()
        .gap(12)
        .child(
          div()
            .id("mission-left")
            .flex_1()
            .min_w(0)
            .min_h(0)
            .overflow_y_scrollbar()
            .child(
              v_flex()
                .gap(10)
                .when(Boolean(noteCard), (el) => el.child(noteCard))
                .when(hasHierarchy, (el) =>
                  el.child(renderFleetTree(v, t, cx, allPanes, { includeOtherPanes: false, skipFocusedSingleCoord: false, keyPrefix: "rc-" }))
                )
                .when(otherPanes.length > 0, (el) =>
                  el
                    .child(div().text_size(10.5).font_semibold().text_color(t.dim).child(`OTHER PANES (${otherPanes.length})`))
                    .children(renderTwoColPanes(v, t, cx, otherPanes, "ms-"))
                )
                .when(Boolean(v.previewPane), (el) => el.child(renderPreviewDrawer(v, t, cx, { idPrefix: "ms", wide: true })))
            )
        )
        .child(
          div()
            .id("mission-right")
            .w(340)
            .flex_none()
            .min_h(0)
            .overflow_y_scrollbar()
            .child(
              v_flex()
                .gap(10)
                .child(renderAttentionStrip(v, t, cx, { idPrefix: "rc-a-" }))
                .child(renderPulse(v, t, cx))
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
                        .child(div().flex_1().text_size(10.5).font_semibold().text_color(t.muted).child(`FACTORY BOARD (${v.board.length})`))
                        .child(btn(t, "rc-open-fb", "Open Board", false, (cx) => v.setWorkspaceMode(cx, "factory")))
                    )
                    .when(v.board.length === 0, (el) => el.child(div().text_size(10.5).text_color(t.dim).child("No board specs posted.")))
                    .children(
                      v.board.slice(0, 6).map((b) =>
                        h_flex()
                          .gap(6)
                          .items_center()
                          .child(div().flex_none().px(5).py(1).rounded(4).bg(t.background).text_size(9.5).text_color(boardStatusColor(b.status, t)).child(b.status || "open"))
                          .child(div().flex_1().min_w(0).truncate().text_size(10.5).text_color(t.foreground).child(b.title || b.id))
                      )
                    )
                )
            )
        )
    );
}

function renderFactoryWorkspace(v, t, cx) {
  const counts = boardStatusCounts(v.board);
  const taskPanes = taskPaneLookup(v.tasks);
  const openItems = v.board.filter((x) => x && x.status === "open");
  const claimedItems = v.board.filter((x) => x && x.status === "claimed");
  const reviewItems = v.board.filter((x) => x && (x.status === "verify" || x.status === "needs-human"));
  const archivedItems = v.board.filter((x) => x && (x.status === "done" || x.status === "failed"));
  const composer = renderBoardComposer(v, t, cx, { idPrefix: "kbf-", wide: true });

  const kpiChip = (id, label, value, color) =>
    v_flex()
      .id(id)
      .flex_1()
      .p(7)
      .rounded(7)
      .bg(t.raised)
      .border_1()
      .border_color(value > 0 && color !== t.dim ? withAlpha(color, "66", t.border) : t.border)
      .child(div().text_size(14).font_semibold().text_color(value > 0 ? color : t.dim).child(String(value)))
      .child(div().text_size(9.5).text_color(t.dim).child(label));

  const renderColumn = (id, title, color, items, colPrefix, emptyHint) =>
    v_flex()
      .id(id)
      .flex_1()
      .min_w(0)
      .p(8)
      .gap(6)
      .rounded(8)
      .bg(withAlpha(color, "0e", t.background))
      .border_1()
      .border_color(items.length > 0 ? withAlpha(color, "44", t.border) : t.border)
      .border_t_2()
      .child(
        h_flex()
          .gap(6)
          .items_center()
          .child(div().size(7).rounded(4).bg(color))
          .child(div().flex_1().text_size(10.5).font_semibold().text_color(t.foreground).child(`${title} (${items.length})`))
      )
      .when(items.length === 0, (el) => el.child(div().p(8).text_size(10.5).text_color(t.dim).child(emptyHint)))
      .children(items.map((it) => renderBoardCard(v, t, cx, it, taskPanes, { idPrefix: colPrefix, compact: true })));

  return v_flex()
    .flex_1()
    .min_h(0)
    .gap(10)
    .child(
      h_flex()
        .gap(6)
        .items_center()
        .child(kpiChip("fb-k-open", "OPEN", counts.open, t.muted))
        .child(kpiChip("fb-k-clm", "CLAIMED", counts.claimed, t.ansi6 || t.accent))
        .child(kpiChip("fb-k-ver", "VERIFY", counts.verify, t.ansi3 || t.working || t.accent))
        .child(kpiChip("fb-k-nh", "NEEDS HUMAN", counts.needsHuman, t.red || t.blocked || t.accent))
        .child(kpiChip("fb-k-fail", "FAILED", counts.failed, t.red || t.blocked || t.accent))
        .child(kpiChip("fb-k-done", "DONE", counts.done, t.done || t.ansi2 || t.accent))
        .child(
          btn(t, "fb-toggle-form", v.showBoardForm ? "Close Form" : "+ Post Spec", !v.showBoardForm, (cx) => {
            if (v.showBoardForm) {
              v.showBoardForm = false;
              cx.notify();
            } else {
              v.openBoardForm(cx);
            }
          })
        )
    )
    .when(Boolean(composer), (el) => el.child(composer))
    .child(
      h_flex()
        .flex_1()
        .min_h(0)
        .items_stretch()
        .gap(12)
        .child(
          div()
            .id("fb-left")
            .flex_1()
            .min_w(0)
            .min_h(0)
            .overflow_y_scrollbar()
            .child(
              v_flex()
                .gap(10)
                .child(
                  h_flex()
                    .gap(8)
                    .items_start()
                    .child(renderColumn("fb-col-open", "OPEN", t.muted, openItems, "kb-o-", "Click \"+ Post Spec\" or run harness-ops board post."))
                    .child(renderColumn("fb-col-clm", "CLAIMED", t.ansi6 || t.accent, claimedItems, "kb-c-", "No active leases."))
                    .child(renderColumn("fb-col-rev", "VERIFY & NEEDS HUMAN", t.ansi3 || t.working || t.accent, reviewItems, "kb-r-", "Nothing awaiting review."))
                )
                .when(archivedItems.length > 0, (el) =>
                  el.child(
                    v_flex()
                      .gap(6)
                      .child(
                        h_flex()
                          .id("fb-toggle-arch")
                          .gap(5)
                          .items_center()
                          .cursor_pointer()
                          .on_click((_e, cx) => {
                            v.showArchivedBoard = !v.showArchivedBoard;
                            cx.notify();
                          })
                          .child(
                            div()
                              .text_size(10.5)
                              .font_semibold()
                              .text_color(t.dim)
                              .child(`${v.showArchivedBoard ? "▾" : "▸"} DONE / FAILED (${archivedItems.length})`)
                          )
                      )
                      .when(v.showArchivedBoard, (e2) =>
                        e2.children(
                          archivedItems.map((it) => renderBoardCard(v, t, cx, it, taskPanes, { idPrefix: "kb-a-", compact: true }))
                        )
                      )
                  )
                )
            )
        )
        .child(
          div()
            .id("fb-right")
            .w(320)
            .flex_none()
            .min_h(0)
            .overflow_y_scrollbar()
            .child(
              v_flex()
                .gap(10)
                .child(renderAttentionStrip(v, t, cx, { idPrefix: "fb-a-" }))
                .when(Boolean(v.previewPane), (el) => el.child(renderPreviewDrawer(v, t, cx, { idPrefix: "fb-pv", wide: true })))
            )
        )
    );
}

export function renderFullWorkspace(v, t, cx) {
  const mode = v.activeWorkspaceMode();
  if (mode === "ops") return renderOpsWorkspace(v, t, cx);
  if (mode === "factory") return renderFactoryWorkspace(v, t, cx);
  if (mode === "pulse") {
    return div()
      .id("pulse-ws")
      .flex_1()
      .min_h(0)
      .overflow_y_scrollbar()
      .child(renderPulse(v, t, cx));
  }
  return renderRouterWorkspace(v, t, cx);
}
