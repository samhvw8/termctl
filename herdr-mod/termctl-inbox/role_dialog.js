import { div } from "gpui-kit";
import { v_flex, h_flex, Input } from "gpui-base";
import { panes, props, closeOverlay, openOverlay, notify, shared } from "herdr";
import { btn, pill, shortPath, withAlpha, isAgentPane, toggleDotChip } from "./helpers.js";

function roleBadgeColor(role, t) {
  if (role === "lead") return t.ansi3 || t.working || t.accent;
  if (role === "sub-coord" || role === "coord") return t.ansi6 || t.accent;
  if (role === "area-lead" || role === "auto-lead") return t.accent;
  if (role === "worker") return t.ansi4 || t.muted;
  return t.dim;
}

function roleLabel(role) {
  if (role === "lead") return "★ LEAD ROUTER";
  if (role === "sub-coord") return "SUB-COORD";
  if (role === "coord") return "COORD";
  if (role === "area-lead") return "AREA LEAD";
  if (role === "auto-lead") return "AUTO LEAD";
  if (role === "worker") return "WORKER";
  return "UNMANAGED";
}

function siblingHcPanes(targetPane, tcState) {
  if (!targetPane || !targetPane.startsWith("hc:")) return [];
  const addr = targetPane.slice(3);
  let all = [];
  try {
    all = panes() || [];
  } catch (_) {
    return [];
  }
  const target = all.find((p) => p && p.terminal === addr);
  if (!target || !target.tab) return [];
  const coords = (tcState && tcState.coordinatorsByPane) || {};
  const scopes = (tcState && tcState.scopeByPane) || {};
  const out = [];
  for (const p of all) {
    if (!p || p.tab !== target.tab || !p.terminal || p.terminal === addr) continue;
    if (!isAgentPane(p)) continue;
    const pid = `hc:${p.terminal}`;
    if (coords[pid] || scopes[pid]) continue;
    out.push(pid);
  }
  return out;
}

function seedRoleContextFromState(p, st) {
  const targetPane = p.targetPane || "";
  const coordsByPane = (st && st.coordinatorsByPane) || {};
  const scopeByPane = (st && st.scopeByPane) || {};
  const ownCoord = coordsByPane[targetPane] || null;
  const ownScope = scopeByPane[targetPane] || null;
  let role = "none";
  let parent = "";
  let parentLabel = "";
  if (ownCoord) {
    role = ownCoord.lead ? "lead" : ownCoord.parent ? "sub-coord" : "coord";
    parent = ownCoord.parent || "";
    const pInfo = parent ? coordsByPane[parent] : null;
    parentLabel = (pInfo && pInfo.name) || parent;
  } else if (ownScope) {
    role = ownScope.sub_depth >= 1 ? "area-lead" : "worker";
    parent = ownScope.owner || "";
    const pInfo = parent ? coordsByPane[parent] : null;
    parentLabel = (pInfo && pInfo.name) || parent;
  }
  const coords = Object.entries(coordsByPane).map(([pane, info]) => ({
    pane,
    name: (info && info.name) || pane,
    lead: Boolean(info && info.lead),
    parent: (info && info.parent) || "",
    project: (info && info.project) || "",
    same_folder: false,
  }));
  return {
    pane: targetPane,
    label: p.targetLabel || "",
    folder: p.targetFolder || "",
    role,
    parent,
    parent_label: parentLabel,
    folder_coordinators: [],
    all_coordinators: coords.filter((c) => c.pane !== targetPane),
    auto_role: { value: "on", enabled: true, source: "loading" },
  };
}

function defaultAttachModeForRole(role) {
  if (role === "coord" || role === "sub-coord") return "sub-coord";
  if (role === "area-lead") return "area-lead";
  return "worker";
}

async function loadRoleContextAsync(v, cx) {
  const p = props() || {};
  const targetPane = p.targetPane || "";
  if (!targetPane) {
    v.roleErr = "No target pane specified.";
    cx.notify();
    return;
  }
  v.roleLoading = true;
  v.roleErr = null;
  cx.notify();
  try {
    if (!v.serverInfo || !v.serverInfo.url) {
      v.serverInfo = await v.ensureServer();
    }
    if (!v.serverInfo || !v.serverInfo.url) {
      const st = (() => {
        try {
          return shared("termctl.state") || {};
        } catch (_) {
          return {};
        }
      })();
      const coords = Object.entries(st.coordinatorsByPane || {}).map(([pane, info]) => ({
        pane,
        name: (info && info.name) || pane,
        lead: Boolean(info && info.lead),
        parent: (info && info.parent) || "",
        project: (info && info.project) || "",
        same_folder: false,
      }));
      v.roleCtx = {
        pane: targetPane,
        label: p.targetLabel || "",
        folder: p.targetFolder || "",
        role: (st.coordinatorsByPane && st.coordinatorsByPane[targetPane])
          ? (st.coordinatorsByPane[targetPane].lead ? "lead" : st.coordinatorsByPane[targetPane].parent ? "sub-coord" : "coord")
          : "none",
        folder_coordinators: [],
        all_coordinators: coords.filter((c) => c.pane !== targetPane),
        auto_role: { value: "on", enabled: true, source: "offline" },
      };
      v.roleErr = "Local server offline — showing cached state.";
    } else {
      const qs = `pane=${encodeURIComponent(targetPane)}${p.targetFolder ? `&folder=${encodeURIComponent(p.targetFolder)}` : ""}`;
      const data = await v.apiFetch(`/api/panes/context?${qs}`);
      if (data) {
        if (!data.folder && p.targetFolder) data.folder = p.targetFolder;
        if (!data.label && p.targetLabel) data.label = p.targetLabel;
        v.roleCtx = data;
        if (!v.roleAttachModeUserSet) {
          v.roleAttachMode = defaultAttachModeForRole(data.role);
          v.roleAttachSubDepth = v.roleAttachMode === "area-lead" ? 1 : 0;
        }
      }
    }
  } catch (err) {
    v.roleErr = String(err && err.message ? err.message : err);
  } finally {
    v.roleLoading = false;
    cx.notify();
  }
}

export function loadRoleContext(v, cx) {
  cx.spawn(async (spawnCx) => {
    await loadRoleContextAsync(v, spawnCx);
  });
}

export function runRoleDialogAction(v, clickCx, path, body, successMsg, opts = {}) {
  const closeOnSuccess = opts.closeOnSuccess !== false;
  if (v.roleBusy) return;
  clickCx.spawn(async (cx) => {
    v.roleBusy = true;
    v.roleErr = null;
    cx.notify();
    try {
      if (!v.serverInfo || !v.serverInfo.url) {
        v.serverInfo = await v.ensureServer();
      }
      if (!v.serverInfo || !v.serverInfo.url) {
        throw new Error("local serve server is offline");
      }
      const res = await v.apiFetch(path, {
        method: "POST",
        body: JSON.stringify(body),
      });
      const ov = props()?.overlay;
      notify({ title: "Termctl", body: successMsg(res), level: res && res.overridden ? "warning" : "info", timeout: 2600 });
      if (closeOnSuccess && ov) {
        closeOverlay(ov);
      } else {
        await loadRoleContextAsync(v, cx);
      }
    } catch (err) {
      v.roleErr = String(err && err.message ? err.message : err);
    } finally {
      v.roleBusy = false;
      cx.notify();
    }
  });
}

function roleCard(t, id, title, desc, accent, active, busy, onClick) {
  return v_flex()
    .id(id)
    .flex_1()
    .min_w(0)
    .p(9)
    .gap(3)
    .rounded(8)
    .bg(active ? withAlpha(accent, "1c", t.raised) : t.raised)
    .border_1()
    .border_color(active ? accent : t.border)
    .when(!busy, (el) =>
      el
        .cursor_pointer()
        .hover((s) => s.border_color(accent).bg(active ? withAlpha(accent, "24", t.raised) : (t.hover || t.raised)))
        .on_click((_e, cx) => {
          cx.stop_propagation();
          onClick(cx);
        })
    )
    .when(busy, (el) => el.opacity(0.6))
    .child(
      h_flex()
        .gap(5)
        .items_center()
        .child(div().flex_1().min_w(0).truncate().text_size(11.5).font_semibold().text_color(active ? accent : t.foreground).child(title))
        .when(active, (el) => el.child(pill(`${id}-act`, "ACTIVE", accent, withAlpha(accent, "28", t.background), 8.5, true)))
    )
    .child(div().text_size(10).text_color(t.muted).child(desc));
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

export function renderRoleDialog(v, t, cx) {
  const p = props() || {};
  const ov = p.overlay;
  const tcState = (() => {
    try {
      return shared("termctl.state") || {};
    } catch (_) {
      return {};
    }
  })();
  const ctxData = v.roleCtx || seedRoleContextFromState(p, tcState);
  const paneId = ctxData.pane || p.targetPane || "";
  const folder = ctxData.folder || p.targetFolder || "";
  const label = ctxData.label || paneId || "Pane Role";
  const badgeCol = roleBadgeColor(ctxData.role, t);
  const gold = t.ansi3 || t.working || t.accent;
  const teal = t.ansi6 || t.accent;
  const errColor = t.red || t.blocked || t.accent;
  const busy = Boolean(v.roleBusy);
  const loading = Boolean(v.roleLoading);
  const canSupervise = ["lead", "sub-coord", "coord", "area-lead"].includes(ctxData.role);
  const siblings = canSupervise ? siblingHcPanes(paneId, tcState) : [];
  const coords = Array.isArray(ctxData.all_coordinators) ? ctxData.all_coordinators : [];
  const autoLoading = loading && !v.roleCtx;
  const autoOn = !(ctxData.auto_role && ctxData.auto_role.enabled === false);
  const attachMode = v.roleAttachMode || defaultAttachModeForRole(ctxData.role);

  const close = () => {
    if (ov) closeOverlay(ov);
  };

  return v_flex()
    .id("role-dialog-root")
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
                .child(div().min_w(0).truncate().text_size(13.5).font_semibold().text_color(t.foreground).child(label))
                .child(pill("rd-role-pill", roleLabel(ctxData.role), badgeCol, withAlpha(badgeCol, "24", t.raised), 9.5, true))
            )
            .child(
              div()
                .min_w(0)
                .truncate()
                .text_size(10.5)
                .text_color(t.dim)
                .child([paneId, folder ? shortPath(folder) : ""].filter(Boolean).join(" · "))
            )
        )
        .when(Boolean(ctxData.parent && ctxData.parent.startsWith("hc:")), (el) =>
          el.child(
            btn(t, "rd-jump-parent", `↑ ${ctxData.parent_label || ctxData.parent}`, false, () => {
              v.focusPaneTarget(ctxData.parent);
              close();
            }).tooltip("Jump to parent coordinator")
          )
        )
        .child(btn(t, "rd-close", "×", false, close).w(24).px(0).justify_center().tooltip("Close (Esc)"))
    )
    .when(Boolean(v.roleErr), (el) =>
      el.child(
        div()
          .p(8)
          .rounded(7)
          .bg(withAlpha(errColor, "18", t.raised))
          .border_1()
          .border_color(errColor)
          .text_size(10.5)
          .text_color(errColor)
          .child(v.roleErr)
      )
    )
    .when(Boolean(v.roleLoading), (el) =>
      el.child(div().text_size(10.5).text_color(t.dim).child("Loading pane role context…"))
    )
    // 2x2 Role preset cards
    .child(
      v_flex()
        .gap(6)
        .child(div().text_size(9.5).font_semibold().text_color(t.dim).child("PROMOTE / ASSIGN ROLE"))
        .child(
          h_flex()
            .gap(6)
            .child(
              roleCard(
                t,
                "rd-make-lead",
                "★ Lead Router",
                "Global router · demotes previous lead",
                gold,
                ctxData.role === "lead",
                busy,
                (cx) =>
                  runRoleDialogAction(
                    v,
                    cx,
                    "/api/panes/role",
                    { pane: paneId, role: "lead", project: folder },
                    () => `${paneId} → Lead Meta-Coordinator`
                  )
              )
            )
            .child(
              roleCard(
                t,
                "rd-make-sub",
                "Sub-Coordinator",
                "Workspace coord · links under Lead",
                teal,
                ctxData.role === "sub-coord",
                busy,
                (cx) =>
                  runRoleDialogAction(
                    v,
                    cx,
                    "/api/panes/role",
                    { pane: paneId, role: "sub-coord", project: folder },
                    (r) => `${paneId} → Sub-Coord${r?.coordinator?.parent ? ` (↑ ${r.coordinator.parent})` : ""}`
                  )
              )
            )
        )
        .child(
          h_flex()
            .gap(6)
            .child(
              roleCard(
                t,
                "rd-make-coord",
                "Standalone Coord",
                "Root coord · keeps Lead slot free",
                teal,
                ctxData.role === "coord",
                busy,
                (cx) =>
                  runRoleDialogAction(
                    v,
                    cx,
                    "/api/panes/role",
                    { pane: paneId, role: "coord", project: folder },
                    () => `${paneId} → Standalone Coordinator`
                  )
              )
            )
            .child(
              roleCard(
                t,
                "rd-make-area",
                "Area Lead",
                "Sub-depth 1 · delegates to workers",
                t.accent,
                ctxData.role === "area-lead",
                busy,
                (cx) =>
                  runRoleDialogAction(
                    v,
                    cx,
                    "/api/panes/role",
                    { pane: paneId, role: "area-lead", sub_depth: 1, notify: v.roleNotify },
                    (r) => `${paneId} → Area Lead under ${r?.owner || "coordinator"}`
                  )
              )
            )
        )
    )
    // Attach section
    .child(
      v_flex()
        .gap(7)
        .p(10)
        .rounded(8)
        .bg(t.raised)
        .border_1()
        .border_color(t.border)
        .child(
          h_flex()
            .gap(6)
            .items_center()
            .child(div().flex_1().text_size(9.5).font_semibold().text_color(t.dim).child("ATTACH TO COORDINATOR"))
            .child(
              h_flex()
                .p(2)
                .gap(2)
                .rounded(6)
                .bg(t.background)
                .border_1()
                .border_color(t.border)
                .child(segPill(t, "rd-mode-worker", "Worker", attachMode === "worker", (cx) => { v.roleAttachMode = "worker"; v.roleAttachSubDepth = 0; v.roleAttachModeUserSet = true; cx.notify(); }))
                .child(segPill(t, "rd-mode-area", "Area Lead", attachMode === "area-lead", (cx) => { v.roleAttachMode = "area-lead"; v.roleAttachSubDepth = 1; v.roleAttachModeUserSet = true; cx.notify(); }))
                .child(segPill(t, "rd-mode-sub", "Sub-Coord", attachMode === "sub-coord", (cx) => { v.roleAttachMode = "sub-coord"; v.roleAttachModeUserSet = true; cx.notify(); }))
            )
            .child(
              toggleDotChip(
                t,
                "rd-mode-notify",
                v.roleNotify ? "Notify: ON" : "Notify: OFF",
                Boolean(v.roleNotify),
                (cx) => {
                  v.roleNotify = !v.roleNotify;
                  cx.notify();
                },
                { activeBorder: t.accent, onColor: t.accent, disabled: busy, tooltip: "Send a notification message when attaching" }
              )
            )
        )
        .when(attachMode !== "sub-coord", (el) =>
          el.child(
            v_flex()
              .gap(3)
              .child(div().text_size(9.5).text_color(t.dim).child("Scope name (optional — blank auto-names)"))
              .child(
                Input.new(v.roleScopeInput)
                  .w_full()
                  .h(26)
                  .px(8)
                  .rounded(6)
                  .border_1()
                  .border_color(t.input)
                  .bg(t.background)
                  .text_size(11)
                  .text_color(t.foreground)
              )
          )
        )
        .when(!loading && coords.length === 0, (el) =>
          el.child(div().py(6).text_size(10.5).text_color(t.dim).child("No other active coordinators."))
        )
        .when(coords.length > 0, (el) =>
          el.child(
            div()
              .id("rd-coords-scroll")
              .max_h(190)
              .overflow_y_scrollbar()
              .child(
                v_flex()
                  .gap(4)
                  .children(
                    coords.map((c) => {
                      const col = c.lead ? gold : c.same_folder ? teal : t.accent;
                      const isCurrentParent = Boolean(ctxData.parent && ctxData.parent === c.pane);
                      const rowDisabled = busy || isCurrentParent;
                      return h_flex()
                        .id(`rd-att-${c.pane}`)
                        .p(7)
                        .gap(7)
                        .items_center()
                        .rounded(7)
                        .bg(t.background)
                        .border_1()
                        .border_color(isCurrentParent || c.same_folder ? teal : t.border)
                        .when(rowDisabled, (e2) => e2.opacity(0.65))
                        .when(!rowDisabled, (e2) =>
                          e2
                            .cursor_pointer()
                            .hover((s) => s.border_color(col).bg(t.hover || t.raised))
                            .on_click((_e, cx) => {
                              cx.stop_propagation();
                              if (attachMode === "sub-coord") {
                                runRoleDialogAction(
                                  v,
                                  cx,
                                  "/api/panes/role",
                                  { pane: paneId, role: "sub-coord", parent: c.pane, project: folder },
                                  (r) => `Reparented ${paneId} → ↑ ${r?.coordinator?.parent || c.pane}`
                                );
                                return;
                              }
                              runRoleDialogAction(
                                v,
                                cx,
                                "/api/panes/attach",
                                {
                                  pane: paneId,
                                  owner: c.pane,
                                  name: (v.roleScopeName || "").trim(),
                                  sub_depth: attachMode === "area-lead" ? 1 : 0,
                                  notify: Boolean(v.roleNotify),
                                  force: Boolean(ctxData.parent && ctxData.parent !== c.pane),
                                },
                                (r) => `Attached ${paneId} → ${r?.owner_name || r?.owner} (${r?.scope?.name || "scope"})`
                              );
                            })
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
                                .child(div().min_w(0).truncate().text_size(11).font_semibold().text_color(t.foreground).child(c.lead ? `★ ${c.name || c.pane}` : (c.name || c.pane)))
                                .when(isCurrentParent, (e2) => e2.child(pill(`rd-cur-${c.pane}`, "ATTACHED", teal, withAlpha(teal, "28", t.raised), 8.5, true)))
                                .when(Boolean(c.same_folder), (e2) => e2.child(pill(`rd-sf-${c.pane}`, "SAME FOLDER", teal, withAlpha(teal, "22", t.raised), 8.5, true)))
                                .when(Boolean(c.lead), (e2) => e2.child(pill(`rd-ld-${c.pane}`, "LEAD", gold, withAlpha(gold, "22", t.raised), 8.5, true)))
                            )
                            .child(div().min_w(0).truncate().text_size(9.5).text_color(t.dim).child([c.pane, c.project ? shortPath(c.project) : ""].filter(Boolean).join(" · ")))
                        )
                        .child(div().flex_none().text_size(10).font_medium().text_color(isCurrentParent ? teal : col).child(isCurrentParent ? "Attached" : "Attach →"));
                    })
                  )
              )
          )
        )
    )
    // Footer actions
    .child(
      h_flex()
        .pt(2)
        .gap(6)
        .items_center()
        .flex_wrap()
        .when(siblings.length > 0, (el) =>
          el.child(
            btn(
              t,
              "rd-adopt-tab",
              `Adopt Tab (${siblings.length})`,
              false,
              (cx) =>
                runRoleDialogAction(
                  v,
                  cx,
                  "/api/panes/adopt-batch",
                  { owner: paneId, panes: siblings },
                  (r) => {
                    const adopted = Array.isArray(r?.adopted) ? r.adopted.length : 0;
                    const skipped = Array.isArray(r?.skipped) ? r.skipped : [];
                    if (adopted === 0 && skipped.length > 0) {
                      const reason = (skipped[0] && (skipped[0].reason || skipped[0].error)) || "skipped";
                      return `Adopted 0 panes (${skipped.length} skipped: ${reason})`;
                    }
                    return `Adopted ${adopted} pane(s) under ${paneId}`;
                  }
                ),
              busy
            ).tooltip("Attach all unmanaged agent panes in this tab")
          )
        )
        .when(Boolean(folder), (el) =>
          el.child(
            toggleDotChip(
              t,
              "rd-toggle-auto",
              autoLoading ? "Auto-Role: …" : `Auto-Role: ${autoOn ? "ON" : "OFF"}`,
              !autoLoading && autoOn,
              (cx) =>
                runRoleDialogAction(
                  v,
                  cx,
                  "/api/config/auto-role",
                  { space: folder, toggle: true },
                  (r) => r && r.overridden
                    ? `Wrote ${r.written_value}, but ${r.source} keeps auto-role ${r.value}`
                    : `Auto-role for ${shortPath(folder)}: ${r?.value || "updated"}`,
                  { closeOnSuccess: false }
                ),
              { disabled: busy || autoLoading, tooltip: "Toggle automatic coordinator/lead promotion for this folder" }
            )
          )
        )
        .when(Boolean(paneId.startsWith("hc:")), (el) =>
          el.child(
            btn(t, "rd-move-space", "Move…", false, () => {
              close();
              openOverlay({
                mod: "termctl-inbox",
                kind: "dialog",
                width: 500,
                props: { mode: "move-space", targetPane: paneId, targetFolder: folder, targetLabel: label },
              });
            }, busy).tooltip("Move this live pane to another Herdr space")
          )
        )
        .when(ctxData.role !== "none", (el) =>
          el.child(
            div()
              .id("rd-role-off")
              .h(24)
              .px(8)
              .flex()
              .items_center()
              .rounded(6)
              .bg(withAlpha(errColor, "14", t.raised))
              .border_1()
              .border_color(withAlpha(errColor, "60", t.border))
              .text_size(10.5)
              .font_medium()
              .text_color(errColor)
              .when(busy, (e2) => e2.opacity(0.55))
              .when(!busy, (e2) =>
                e2
                  .cursor_pointer()
                  .hover((s) => s.bg(withAlpha(errColor, "24", t.raised)).border_color(errColor))
                  .on_click((_e, cx) => {
                    cx.stop_propagation();
                    runRoleDialogAction(
                      v,
                      cx,
                      "/api/panes/role",
                      { pane: paneId, role: "off" },
                      () => `Cleared role on ${paneId}`
                    );
                  })
              )
              .child("Clear Role")
          )
        )
        .child(div().flex_1())
        .child(btn(t, "rd-done-close", "Close", false, close))
    );
}
