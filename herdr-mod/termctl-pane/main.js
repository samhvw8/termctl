import { View, div, svg, image } from "gpui-kit";
import { h_flex } from "gpui-base";
import { panes, terminals, spaces, props, run, theme, home, shared, setShared, openOverlay } from "herdr";

const WORKSPACE_TAB_NAMES = new Set([
  "Ops Deck",
  "Router Cockpit",
  "Mission Control",
  "Factory Board",
  "Termctl Pulse",
]);

function openOrSelectWorkspaceTab(mode, fallbackTitle) {
  const normalized = mode === "mission" ? "router" : mode;
  let list = [];
  try {
    list = spaces() || [];
  } catch (_) {}
  const ordered = [
    ...list.filter((s) => s && s.active),
    ...list.filter((s) => s && !s.active),
  ];
  for (const sp of ordered) {
    if (!sp || !Array.isArray(sp.tabs)) continue;
    const hit = sp.tabs.find((tb) => tb && WORKSPACE_TAB_NAMES.has(tb.name));
    if (hit) {
      setShared("termctl.workspaceTarget", { mode: normalized, seq: Date.now() });
      run("tab.rename", { id: hit.id, name: fallbackTitle });
      run("space.select", { id: sp.id });
      run("tab.select", { id: hit.id });
      return;
    }
  }
  setShared("termctl.workspaceTarget", { mode: normalized, seq: Date.now() });
  run("tab.new", { name: fallbackTitle, mod: "termctl-inbox", props: { mode } });
}

function icon(p, size, color) {
  if (!p?.icon) return null;
  return p.tint ? svg(p.icon).size(size).flex_none().text_color(color) : image(p.icon).w(size).h(size).flex_none();
}

function folder(cwd) {
  if (!cwd) return "";
  const h = home();
  return cwd === h ? "~" : cwd.startsWith(h + "/") ? "~" + cwd.slice(h.length) : cwd;
}

function withAlpha(color, alphaHex, fallback) {
  if (typeof color === "string" && color.startsWith("#")) {
    if (color.length === 7) return color + alphaHex;
    if (color.length === 9) return color.slice(0, 7) + alphaHex;
  }
  return fallback;
}

function programInk(theme, background) {
  const rgb = [1, 3, 5].map((i) => parseInt(background.slice(i, i + 2), 16));
  const linear = (channel) => {
    const srgb = channel / 255;
    return srgb <= 0.04045 ? srgb / 12.92 : ((srgb + 0.055) / 1.055) ** 2.4;
  };
  const light = 0.2126 * linear(rgb[0]) + 0.7152 * linear(rgb[1]) + 0.0722 * linear(rgb[2]);
  const black = (light + 0.05) / 0.05;
  const white = 1.05 / (light + 0.05);
  const ink = black >= white ? 0 : 255;
  const mix = (weight) =>
    "#" + rgb.map((channel) => Math.round(channel + (ink - channel) * weight).toString(16).padStart(2, "0")).join("");
  const foreground = mix(1);
  return {
    ...theme,
    foreground,
    muted: foreground,
    dim: mix(0.78),
    hover: mix(0.12),
    accent: foreground,
    working: foreground,
    blocked: foreground,
    done: foreground,
  };
}

function roleColorFor(role, t, hasProgramBg) {
  if (hasProgramBg) return t.foreground;
  if (role === "META-COORDINATOR" || role === "COORDINATOR" || role === "META-COORD" || role === "SUPERAGENT") {
    return t.ansi3 || t.working || t.accent;
  }
  if (role === "LEAD" || role === "LEAD+" || role === "LEAD OF LEADS") return t.accent;
  if (role === "REVIEWER") return t.ansi5 || t.working;
  if (role === "DEFER") return t.dim;
  if (role === "WORKER") return t.ansi4 || t.muted;
  return t.ansi6 || t.accent;
}

function pill(id, text, textColor, bgColor, textSize, semibold) {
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

export default class Pane extends View {
  init() {
    this.hovered = false;
  }

  button(t, id, iconName, command, args) {
    return div()
      .id(id)
      .p(3)
      .rounded(4)
      .text_color(t.dim)
      .hover((s) => s.bg(t.hover).text_color(t.foreground))
      .on_click((_e, cx) => {
        cx.stop_propagation();
        run(command, args);
      })
      .child(svg(`mods/pane/${iconName}.svg`).size(14));
  }

  render() {
    const pane = props()?.pane;
    const all = panes();
    const p = all.find((x) => x.pane === pane);
    if (!p) return div();
    const base = theme();
    const background = p.program_background;
    const t = background ? programInk(base, background) : base;

    const term = p.terminal ? terminals().find((x) => x.address === p.terminal) : null;
    const labels = term?.labels || {};
    const markJob = labels.termctl_job || "";
    const markRole = labels.termctl_role || "";
    const markTask = labels.termctl_task || "";
    const markTitle = labels.termctl_title || "";
    const hasMark = Boolean(markJob || markRole || markTask || markTitle);

    const tcState = shared("termctl.state") || null;
    const hcID = term?.address ? `hc:${term.address}` : "";
    const rawCoord = hcID ? tcState?.coordinatorsByPane?.[hcID] || null : null;
    const coordInfo = rawCoord && typeof rawCoord === "object" ? rawCoord : rawCoord ? { pane: hcID } : null;
    const isCoordinator = Boolean(coordInfo);
    const isLeadRouter = Boolean(coordInfo && coordInfo.lead);
    const coordName = coordInfo?.name || "";
    const coordParent = coordInfo?.parent || "";
    const leadCoordinator = String(tcState?.leadCoordinator || "");
    const primaryCoordinator = String(tcState?.primaryCoordinator || "");
    const stageMode = Boolean(tcState?.stageMode);
    const inboxPending = hcID ? Number(tcState?.pendingByPane?.[hcID] || 0) : 0;
    const activeTasksCount = Number(tcState?.activeTasksCount || 0);
    const blockedCount = Number(tcState?.blockedCount || 0);
    const scopeInfo = (hcID && (tcState?.scopeByPane?.[hcID] || tcState?.scopesByPane?.[hcID])) || null;
    const taskInfo = (hcID && tcState?.taskByPane?.[hcID]) || null;
    const claimInfo = (hcID && tcState?.claimByPane?.[hcID]) || null;

    // A program that sets no title leaves the terminal's address ("t16"): that isn't a name.
    const title = p.title && p.title !== p.terminal && !/^t\d+$/.test(p.title) ? p.title : null;
    const name = p.name || ((p.program?.agent || p.program?.shell) && p.program.name) || title || p.program?.name || "terminal";
    const pic = icon(p.program, 14, p.focused ? t.foreground : t.dim);
    const st = p.status;

    const roleForColor = markRole || (isLeadRouter ? "META-COORDINATOR" : "");
    const coordTint = isLeadRouter ? (t.ansi3 || t.working || t.accent) : (t.ansi6 || t.accent);
    const accentColor = isCoordinator && !markRole ? (background ? t.foreground : coordTint) : roleColorFor(roleForColor, t, Boolean(background));
    const jobColor = background ? t.foreground : (t.ansi6 || t.accent);
    const metaLabel = [markTask, markTitle].filter(Boolean).join(" · ");
    const showLeadJump = Boolean(leadCoordinator.startsWith("hc:") && hcID !== leadCoordinator);
    const showCoordJump = Boolean(!isCoordinator && !showLeadJump && primaryCoordinator.startsWith("hc:") && hcID !== primaryCoordinator);
    const jumpTarget = showLeadJump ? leadCoordinator : primaryCoordinator;
    const jumpLabel = showLeadJump ? "→ Lead" : "→ Coord";

    return h_flex()
      .id(`pane-head-${pane}`)
      .size_full()
      .px(14)
      .gap(8)
      .items_center()
      .when(isCoordinator && !background, (el) =>
        el.bg(withAlpha(accentColor, "28", t.raised)).border_b_2().border_color(accentColor)
      )
      .when(!isCoordinator && !background, (el) => el.bg(t.background))
      .when(isCoordinator && Boolean(background), (el) =>
        el.border_b_2().border_color(accentColor)
      )
      .text_size(12.5)
      .on_hover((hovered, cx) => {
        this.hovered = hovered;
        cx.notify();
      })
      .on_click(() => run("pane.focus", { pane }))
      .when(hasMark || isCoordinator, (el) =>
        el.child(
          div()
            .id(`ph-tick-${pane}`)
            .flex_none()
            .w(isCoordinator ? 4 : 3)
            .h(isCoordinator ? 18 : 16)
            .rounded(2)
            .bg(accentColor)
            .opacity(isCoordinator || p.focused ? 1 : 0.55)
        )
      )
      .when(Boolean(pic), (el) => el.child(div().flex_none().opacity(p.focused || background ? 1 : 0.6).child(pic)))
      .when(!hasMark, (el) =>
        el.child(div().flex_none().truncate().max_w(260).font_medium().text_color(p.focused ? t.foreground : t.muted).child(name))
      )
      .when(hasMark, (el) =>
        el
          .when(Boolean(markJob), (el2) =>
            el2.child(pill(`ph-job-${pane}`, markJob, jobColor, withAlpha(jobColor, "2e", t.hover), 11, true))
          )
          .when(Boolean(markRole), (el2) =>
            el2.child(pill(`ph-role-${pane}`, markRole, accentColor, withAlpha(accentColor, "24", t.hover), 10.5, true))
          )
          .when(Boolean(metaLabel), (el2) =>
            el2.child(div().flex_none().truncate().max_w(220).font_medium().text_color(p.focused ? t.foreground : t.muted).child(metaLabel))
          )
      )
      .when(isCoordinator && !markRole, (el) =>
        el.child(
          pill(
            `ph-coord-${pane}`,
            isLeadRouter
              ? (coordName ? `★ LEAD ROUTER · ${coordName}` : "★ LEAD ROUTER")
              : (coordName ? `★ COORD: ${coordName}` : "★ COORD"),
            t.background,
            accentColor,
            10,
            true
          )
            .cursor_pointer()
            .on_click((_e, cx) => {
              cx.stop_propagation();
              if (hcID) {
                openOverlay({
                  mod: "termctl-inbox",
                  kind: "dialog",
                  width: 500,
                  props: { mode: "role-picker", targetPane: hcID, targetFolder: p.cwd || "", targetLabel: name },
                });
              }
            })
            .tooltip("Configure role, attach, adopt tab, or auto-role")
        )
      )
      .when(isCoordinator && !isLeadRouter && Boolean(coordParent), (el) => {
        const parentObj = tcState?.coordinatorsByPane?.[coordParent];
        const parentText = (parentObj && typeof parentObj === "object" && parentObj.name) || coordParent;
        return el.child(
          pill(
            `ph-parent-${pane}`,
            `↑ ${parentText}`,
            background ? t.foreground : t.muted,
            withAlpha(accentColor, "20", t.hover),
            9.5,
            false
          )
            .when(coordParent.startsWith("hc:"), (e2) =>
              e2.cursor_pointer().tooltip("Jump to parent coordinator").on_click((_e, cx) => {
                cx.stop_propagation();
                run("pane.focus", { terminal: coordParent.slice(3) });
              })
            )
        );
      })
      .when(isCoordinator && (activeTasksCount > 0 || blockedCount > 0), (el) =>
        el.child(
          pill(
            `ph-workers-${pane}`,
            blockedCount > 0 ? `⚠ ${blockedCount} blocked` : `${activeTasksCount} active`,
            blockedCount > 0 ? (t.blocked || accentColor) : (background ? t.foreground : t.muted),
            withAlpha(blockedCount > 0 ? (t.blocked || accentColor) : (background ? t.foreground : t.accent), "20", t.hover),
            10,
            false
          )
        )
      )
      .when(isCoordinator, (el) =>
        el
          .child(
            pill(
              `ph-stage-${pane}`,
              stageMode ? "Exit Stage" : "Stage",
              stageMode ? t.background : (background ? t.foreground : accentColor),
              stageMode ? accentColor : withAlpha(background ? t.foreground : accentColor, "28", t.hover),
              10,
              true
            )
              .cursor_pointer()
              .on_click((_e, cx) => {
                cx.stop_propagation();
                run("termctl-inbox.toggle-stage");
              })
          )
          .child(
            pill(
              `ph-mission-${pane}`,
              "Mission",
              background ? t.foreground : t.accent,
              withAlpha(background ? t.foreground : t.accent, "20", t.hover),
              10,
              true
            )
              .cursor_pointer()
              .on_click((_e, cx) => {
                cx.stop_propagation();
                openOrSelectWorkspaceTab("mission", "Mission Control");
              })
          )
      )
      .when(!isCoordinator && Boolean(claimInfo), (el) => {
        const left = claimInfo.liveClaim && claimInfo.expires_at ? Math.round(claimInfo.expires_at - Date.now() / 1000) : null;
        const expired = left !== null && left <= 0;
        const urgent = left !== null && left > 0 && left < 300;
        const ttl = left === null ? "" : expired ? "expired" : left < 60 ? `${left}s` : `${Math.round(left / 60)}m`;
        const extra = claimInfo.extraCount > 0 ? ` +${claimInfo.extraCount}` : "";
        const isHuman = claimInfo.status === "needs-human" || claimInfo.status === "failed";
        const isVerify = claimInfo.status === "verify";
        const label = isHuman
          ? `${claimInfo.status === "failed" ? "FAILED" : "NEEDS HUMAN"} ${claimInfo.id}${extra}`
          : isVerify
          ? `VERIFY ${claimInfo.id}${extra}`
          : `CLAIM ${claimInfo.id}${ttl ? ` · ${ttl}` : ""}${extra}`;
        const claimColor = background
          ? t.foreground
          : isHuman || expired
          ? (t.blocked || t.red || t.accent)
          : urgent || isVerify
          ? (t.ansi3 || t.working || t.accent)
          : (t.done || t.ansi6 || t.accent);
        return el.child(
          pill(
            `ph-claim-${pane}`,
            label,
            claimColor,
            withAlpha(claimColor, "24", t.hover),
            10,
            true
          )
            .cursor_pointer()
            .on_click((_e, cx) => {
              cx.stop_propagation();
              openOrSelectWorkspaceTab("factory", "Factory Board");
            })
        );
      })
      .when(!isCoordinator && !markRole && Boolean(scopeInfo), (el) =>
        el.child(pill(`ph-scope-${pane}`, `LEAD: ${scopeInfo.name}`, background ? t.foreground : t.accent, withAlpha(background ? t.foreground : t.accent, "20", t.hover), 10, false))
      )
      .when(!isCoordinator && !markRole && !scopeInfo && Boolean(taskInfo), (el) =>
        el.child(pill(`ph-task-${pane}`, `TASK: ${taskInfo.id}`, background ? t.foreground : t.muted, withAlpha(background ? t.foreground : t.muted, "20", t.hover), 10, false))
      )
      .when(inboxPending > 0, (el) =>
        el.child(
          pill(
            `ph-inbox-${pane}`,
            `Inbox (${inboxPending})`,
            background ? t.foreground : (t.blocked || t.accent),
            withAlpha(background ? t.foreground : (t.blocked || t.accent), "28", t.hover),
            10,
            true
          )
            .cursor_pointer()
            .on_click((_e, cx) => {
              cx.stop_propagation();
              run("mod.open", { name: "termctl-inbox" });
            })
        )
      )
      .when(p.zoomed, (el) =>
        el.child(
          h_flex()
            .id(`ph-zoomed-${pane}`)
            .flex_none()
            .h(20)
            .px(7)
            .gap(5)
            .items_center()
            .rounded(6)
            .bg(t.accent + "24")
            .text_size(11)
            .font_medium()
            .text_color(t.accent)
            .cursor_pointer()
            .hover((s) => s.bg(t.accent + "38"))
            .tooltip("Show all panes")
            .on_click((_e, cx) => {
              cx.stop_propagation();
              run("pane.zoom", { pane });
            })
            .child(svg("mods/pane/unzoom.svg").size(12))
            .child(`Zoomed · ${all.filter((o) => o.tab === p.tab).length} panes`)
        )
      )
      .child(div().flex_1().truncate().text_color(t.dim).child(p.branch ? `${folder(p.cwd)} · ${p.branch}` : folder(p.cwd)))
      .when(st === "working", (el) =>
        el.child(svg("mods/workspace-chrome/spinner.svg").size(12).flex_none().text_color(t.working).spin(900))
      )
      .when(st === "blocked", (el) =>
        el.child(
          div()
            .flex_none()
            .px(6)
            .h(18)
            .flex()
            .items_center()
            .rounded(5)
            .bg(t.blocked + "26")
            .text_size(10.5)
            .font_semibold()
            .text_color(t.blocked)
            .child("Needs you")
        )
      )
      .when(st === "done", (el) => el.child(div().size(7).flex_none().rounded(4).bg(t.done)))
      .when(Boolean(hcID) && this.hovered, (el) =>
        el.child(
          pill(
            `ph-move-btn-${pane}`,
            "Move",
            background ? t.foreground : t.muted,
            withAlpha(t.accent, "18", t.hover),
            9.5,
            false
          )
            .cursor_pointer()
            .tooltip("Move this pane to another space")
            .on_click((_e, cx) => {
              cx.stop_propagation();
              openOverlay({
                mod: "termctl-inbox",
                kind: "dialog",
                width: 500,
                props: { mode: "move-space", targetPane: hcID, targetFolder: p.cwd || "", targetLabel: name },
              });
            })
        )
      )
      .when(!isCoordinator && Boolean(hcID) && this.hovered, (el) =>
        el.child(
          pill(
            `ph-role-btn-${pane}`,
            "Role",
            background ? t.foreground : t.muted,
            withAlpha(t.accent, "18", t.hover),
            9.5,
            false
          )
            .cursor_pointer()
            .tooltip("Assign role or attach to a coordinator")
            .on_click((_e, cx) => {
              cx.stop_propagation();
              openOverlay({
                mod: "termctl-inbox",
                kind: "dialog",
                width: 500,
                props: { mode: "role-picker", targetPane: hcID, targetFolder: p.cwd || "", targetLabel: name },
              });
            })
        )
      )
      .when(showLeadJump || showCoordJump, (el) => {
        const jumpColor = background ? t.foreground : (t.ansi3 || t.working || t.accent);
        return el.child(
          pill(
            `ph-jump-coord-${pane}`,
            jumpLabel,
            jumpColor,
            withAlpha(jumpColor, "24", t.hover),
            10,
            true
          )
            .cursor_pointer()
            .hover((s) => s.bg(withAlpha(jumpColor, "3a", t.hover)))
            .on_click((_e, cx) => {
              cx.stop_propagation();
              run("pane.focus", { terminal: jumpTarget.slice(3) });
            })
        );
      })
      .when(this.hovered, (el) =>
        el
          .child(this.button(t, `ph-r-${pane}`, "split-right", "pane.split", { direction: "right", pane }))
          .child(this.button(t, `ph-d-${pane}`, "split-down", "pane.split", { direction: "down", pane }))
          .child(this.button(t, `ph-z-${pane}`, p.zoomed ? "unzoom" : "zoom", "pane.zoom", { pane }))
          .child(this.button(t, `ph-x-${pane}`, "close", "pane.close", { pane }))
      );
  }
}
