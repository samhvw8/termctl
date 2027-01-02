import { div } from "gpui-kit";
import { v_flex, h_flex, Input } from "gpui-base";
import { exec } from "herdr";
import {
  withAlpha,
  shortPath,
  isHttpUrl,
  resolveArtifactPath,
  riskColors,
  ttlText,
  ttlUrgency,
  readLocalTerminalTail,
  btn,
  pill,
  boardStatusColor,
  paneStatusColor,
  shortPaneStatus,
  paneDisplayTitle,
  shortPaneId,
  partitionScopeTasks,
} from "./helpers.js";

export function renderChannelBanner(v, t) {
  const ch = v.channels || {};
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

export function renderErrorBanners(v, t) {
  const errColor = t.red || t.blocked || t.accent;
  if (!v.actionErr && !v.connErr) return null;
  return v_flex()
    .gap(4)
    .when(Boolean(v.actionErr), (el) =>
      el.child(
        h_flex()
          .id("action-err-banner")
          .px(8)
          .py(5)
          .gap(6)
          .items_center()
          .rounded(6)
          .bg(withAlpha(errColor, "18", t.raised))
          .border_1()
          .border_color(errColor)
          .child(div().flex_1().min_w(0).text_size(10.5).text_color(errColor).child(v.actionErr))
          .child(
            btn(t, "dismiss-action-err", "×", false, (cx) => {
              v.actionErr = null;
              cx.notify();
            })
          )
      )
    )
    .when(Boolean(v.connErr), (el) =>
      el.child(
        div()
          .id("conn-err-banner")
          .px(8)
          .py(5)
          .rounded(6)
          .bg(t.raised)
          .border_1()
          .border_color(t.input)
          .text_size(10.5)
          .text_color(t.yellow || t.working || errColor)
          .child(v.connErr)
      )
    );
}

export function renderNoteCard(v, t) {
  if (!v.notePreview) return null;
  const np = v.notePreview;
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
        .child(div().flex_1().min_w(0).truncate().text_size(11).font_semibold().text_color(t.foreground).child(np.title || shortPath(np.path)))
        .child(btn(t, "close-note", "Close", false, (cx) => {
          v.notePreview = null;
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

export function renderPreviewDrawer(v, t, cx, opts = {}) {
  if (!v.previewPane) return null;
  const idPrefix = opts.idPrefix || "pv";
  const fp = v.previewPane;
  const isHc = fp.id && fp.id.startsWith("hc:");
  return v_flex()
    .p(opts.wide ? 10 : 9)
    .gap(6)
    .rounded(8)
    .bg(opts.wide ? t.raised : t.background)
    .border_1()
    .border_color(t.accent)
    .child(
      h_flex()
        .gap(5)
        .items_center()
        .child(div().flex_1().min_w(0).truncate().text_size(opts.wide ? 11.5 : 11).font_semibold().text_color(t.foreground).child(`Screen: ${fp.label || fp.id}`))
        .when(isHc, (el) => el.child(btn(t, `${idPrefix}-foc`, "Focus", false, () => v.focusPaneTarget(fp.id))))
        .child(btn(t, `${idPrefix}-int`, "Interrupt", false, (cx) => v.interruptPane(cx, fp.id)))
        .child(btn(t, `${idPrefix}-close`, "Close", false, (cx) => {
          v.previewPane = null;
          v.previewLines = [];
          cx.notify();
        }))
    )
    .child(div().truncate().text_size(9.5).text_color(t.dim).child([fp.id, fp.harness, shortPath(fp.folder)].filter(Boolean).join(" · ")))
    .child(
      v_flex()
        .p(opts.wide ? 7 : 6)
        .gap(1)
        .rounded(5)
        .bg(opts.wide ? t.background : t.raised)
        .children(
          (v.previewLines || []).map((line) =>
            div().text_size(opts.wide ? 10.5 : 10).text_color(t.muted).child(line || " ")
          )
        )
    )
    .child(
      h_flex()
        .pt(2)
        .gap(6)
        .child(
          Input.new(v.sendInput)
            .flex_1()
            .h(26)
            .px(8)
            .rounded(5)
            .border_1()
            .border_color(t.input)
            .bg(opts.wide ? t.background : t.raised)
            .text_size(11.5)
            .text_color(t.foreground)
        )
        .child(btn(t, `${idPrefix}-send`, "Send", true, (cx) => v.submitPaneSend(cx)))
    );
}

export function renderInbox(v, t, cx, opts = {}) {
  const idPrefix = opts.idPrefix || "";
  const items = opts.pendingOnly ? v.inbox.filter((x) => x.status === "pending") : v.inbox;
  if (items.length === 0) {
    return div().p(12).text_size(11.5).text_color(t.dim).child("Inbox clear. No pending asks or dialogs.");
  }
  return v_flex().gap(8).children(
    items.map((it) => {
      const rc = riskColors(it.risk, t);
      const isDlg = it.source === "dialog" && it.dialog;
      const ask = it.ask;
      const isHc = it.pane && it.pane.startsWith("hc:");
      const boardID = (ask && ask.board_id) || it.board_id || "";
      const card = v_flex()
        .id(`${idPrefix}card-${it.id}`)
        .p(9)
        .gap(5)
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
                .flex_none()
                .px(6)
                .py(1)
                .rounded(4)
                .bg(rc.bg)
                .text_color(rc.fg)
                .text_size(10)
                .font_semibold()
                .child(isDlg ? "DIALOG" : (it.risk || "med").toUpperCase())
            )
            .child(div().flex_1().min_w(0).text_size(12).font_semibold().text_color(t.foreground).child(it.title))
        )
        .child(
          h_flex()
            .gap(5)
            .items_center()
            .child(
              div()
                .flex_1()
                .min_w(0)
                .truncate()
                .text_size(10)
                .text_color(t.dim)
                .child([it.backend, it.harness, shortPath(it.project)].filter(Boolean).join(" · "))
            )
            .when(Boolean(boardID), (el) =>
              el.child(
                pill(
                  `${idPrefix}brd-chip-${it.id}`,
                  `Board ${boardID}`,
                  t.ansi6 || t.accent,
                  withAlpha(t.ansi6 || t.accent, "24", t.hover),
                  9.5,
                  true
                )
                  .cursor_pointer()
                  .on_click((_e, cx) => {
                    cx.stop_propagation();
                    v.jumpToBoardItem(cx, boardID);
                  })
              )
            )
            .when(isHc, (el) =>
              el
                .child(btn(t, `${idPrefix}foc-${it.id}`, "Focus", false, () => v.focusPaneTarget(it.pane)))
                .child(btn(t, `${idPrefix}pek-${it.id}`, "Peek", false, () => v.peekPaneTarget(it.pane)))
            )
        );

      if (it.summary) {
        card.child(div().text_size(11).text_color(t.muted).child(it.summary));
      }

      if (isDlg) {
        const cacheKey = `${it.dialog.target}:${it.dialog.fingerprint}`;
        const inspected = v.dialogCache[cacheKey];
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
                return btn(
                  t,
                  `${idPrefix}dlg-${it.id}-${opt.n}`,
                  label,
                  isFirstSafe,
                  (cx) =>
                    v.act(cx, {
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
              btn(t, `${idPrefix}dlg-x-${it.id}`, "Deny (Esc)", false, (cx) =>
                v.act(cx, {
                  apiPath: `/api/dialogs/${encodeURIComponent(it.dialog.target)}/deny`,
                  body: { expect: it.dialog.fingerprint },
                  cliFallback: ["inbox", "deny", it.dialog.target, "--expect", it.dialog.fingerprint],
                })
              )
            )
            .child(
              btn(t, `${idPrefix}dlg-re-${it.id}`, "Re-read", false, (cx) =>
                v.inspectDialog(cx, it.dialog.target, it.dialog.fingerprint)
              )
            )
        );
      } else if (ask) {
        if (ask.body) {
          const expanded = v.expandedAsks.has(it.id);
          card.child(
            v_flex()
              .gap(4)
              .child(
                h_flex().child(
                  btn(t, `${idPrefix}body-${it.id}`, expanded ? "Hide Details" : "Details", false, (cx) => {
                    if (expanded) v.expandedAsks.delete(it.id);
                    else v.expandedAsks.add(it.id);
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
          const ap = v.artifactPreviews[it.id];
          card.child(
            v_flex()
              .gap(4)
              .child(
                h_flex()
                  .pt(2)
                  .gap(6)
                  .items_center()
                  .child(div().flex_1().min_w(0).truncate().text_size(10.5).text_color(t.accent).child(shortPath(ask.artifact)))
                  .child(btn(t, `${idPrefix}art-pre-${it.id}`, ap && ap.open ? "Hide" : "Preview", false, (cx) => v.toggleArtifactPreview(cx, it)))
                  .child(
                    btn(t, `${idPrefix}art-op-${it.id}`, "Open", false, (_cx) => {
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
            v_flex().pt(2).gap(5).children(
              ask.options.map((opt) =>
                v_flex()
                  .id(`${idPrefix}opt-wrap-${it.id}-${opt.key}`)
                  .gap(2)
                  .child(
                    btn(
                      t,
                      `${idPrefix}opt-${it.id}-${opt.key}`,
                      `${opt.key}. ${opt.label}${opt.recommended ? " *" : ""}`,
                      Boolean(opt.recommended),
                      (cx) =>
                        v.act(cx, {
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

        const row = h_flex().pt(3).gap(5).flex_wrap();
        if (!ask.options || ask.options.length === 0) {
          row.child(
            btn(t, `${idPrefix}app-${it.id}`, "Approve", true, (cx) =>
              v.act(cx, {
                apiPath: `/api/inbox/${encodeURIComponent(it.id)}/reply`,
                body: { action: "approve" },
                cliFallback: ["inbox", "reply", it.id, "--approve", "--by", "herdr"],
              })
            )
          );
          row.child(
            btn(t, `${idPrefix}rej-${it.id}`, "Reject", false, (cx) =>
              v.act(cx, {
                apiPath: `/api/inbox/${encodeURIComponent(it.id)}/reply`,
                body: { action: "reject" },
                cliFallback: ["inbox", "reply", it.id, "--reject", "--by", "herdr"],
              })
            )
          );
        }
        row.child(
          btn(t, `${idPrefix}rep-${it.id}`, "Reply...", false, (cx) => {
            v.replyTarget = v.replyTarget === it.id ? null : it.id;
            v.replyText = "";
            v.replyInput.set_value("");
            if (v.replyTarget) v.replyInput.focus();
            cx.notify();
          })
        );
        row.child(
          btn(t, `${idPrefix}dis-${it.id}`, "Dismiss", false, (cx) =>
            v.act(cx, {
              apiPath: `/api/inbox/${encodeURIComponent(it.id)}/dismiss`,
              cliFallback: ["inbox", "dismiss", it.id, "--by", "herdr"],
            })
          )
        );
        card.child(row);

        if (v.replyTarget === it.id) {
          card.child(
            h_flex()
              .pt(3)
              .gap(6)
              .child(
                Input.new(v.replyInput)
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
              .child(btn(t, `${idPrefix}send-rep-${it.id}`, "Send", true, (cx) => v.submitReply(cx)))
          );
        }
      }
      return card;
    })
  );
}

export function renderAttentionStrip(v, t, cx, opts = {}) {
  const pending = v.inbox.filter((x) => x.status === "pending");
  if (pending.length === 0) {
    return h_flex()
      .id(`${opts.idPrefix || ""}attn-clear`)
      .px(8)
      .py(4)
      .gap(6)
      .items_center()
      .rounded(6)
      .bg(t.raised)
      .border_1()
      .border_color(t.border)
      .child(div().size(6).rounded(3).bg(t.done || t.accent))
      .child(div().flex_1().text_size(10.5).text_color(t.muted).child("Inbox clear"));
  }
  return v_flex()
    .gap(5)
    .child(
      h_flex()
        .items_center()
        .gap(6)
        .child(
          div()
            .flex_1()
            .text_size(10.5)
            .font_semibold()
            .text_color(t.red || t.blocked || t.accent)
            .child(`ATTENTION (${pending.length})`)
        )
        .when(pending.length > 0 && pending[0].pane && pending[0].pane.startsWith("hc:"), (el) =>
          el.child(btn(t, `${opts.idPrefix || ""}attn-jump-first`, "→ First", false, () => v.focusPaneTarget(pending[0].pane)))
        )
    )
    .child(renderInbox(v, t, cx, { ...opts, pendingOnly: true }));
}

export function renderFocusedContextCard(v, t, cx, opts = {}) {
  const allPanes = v.mergedFleet();
  const { foc, focusedHc, focusedPaneInfo } = v.focusedPaneContext();
  const claimByPane = v.claimByPaneMap();
  const leadCoord = v.leadCoordinator();
  const primaryCoord = v.primaryCoordinator();
  const focusedCoord = focusedHc ? v.coordinators.find((c) => c && c.pane === focusedHc) : null;
  const focusedClaim = focusedHc ? claimByPane[focusedHc] : null;
  const focusedScope = focusedHc ? v.scopes.find((s) => s && s.pane === focusedHc) : null;
  const focusedTask = focusedHc ? v.tasks.find((tk) => tk && tk.pane === focusedHc) : null;
  const offline = !(v.serverInfo && v.serverInfo.url);

  const gold = t.ansi3 || t.working || t.accent;
  const teal = t.ansi6 || t.accent;
  const idPrefix = opts.idPrefix || "fctx-";

  // State A1/A2: focused pane is Lead Router or Sub-Coordinator.
  if (focusedCoord) {
    return renderCoordCard(v, t, cx, { wide: opts.wide, idPrefix: `${idPrefix}c-` });
  }

  // State A3: focused pane holds an active Factory claim or review item.
  if (focusedClaim) {
    const urg = focusedClaim.liveClaim ? ttlUrgency(focusedClaim) : "";
    const stColor = boardStatusColor(focusedClaim.status, t);
    const ttl = focusedClaim.liveClaim ? ttlText(focusedClaim) : "";
    const accent =
      focusedClaim.status === "needs-human" || focusedClaim.status === "failed" || urg === "expired"
        ? (t.red || t.blocked || t.accent)
        : urg === "urgent"
        ? gold
        : stColor;
    const rc = riskColors(focusedClaim.risk, t);
    const extraSuffix = focusedClaim.extraCount > 0 ? ` +${focusedClaim.extraCount}` : "";
    const isConfirming = v.confirmReleaseId === focusedClaim.id;
    const isLiveClaim = focusedClaim.status === "claimed";

    return v_flex()
      .id(`${idPrefix}claim`)
      .p(opts.wide ? 10 : 8)
      .gap(5)
      .rounded(8)
      .bg(withAlpha(accent, "18", t.raised))
      .border_1()
      .border_color(accent)
      .child(
        h_flex()
          .gap(5)
          .items_center()
          .flex_wrap()
          .child(
            pill(
              `${idPrefix}cl-id`,
              `${isLiveClaim ? "CLAIM" : "SPEC"} ${focusedClaim.id}${ttl ? ` · ${ttl}` : ""}${extraSuffix}`,
              t.background,
              accent,
              9.5,
              true
            )
          )
          .child(pill(`${idPrefix}cl-st`, focusedClaim.status.toUpperCase(), stColor, withAlpha(stColor, "22", t.background), 9, true))
          .child(pill(`${idPrefix}cl-rk`, focusedClaim.risk.toUpperCase(), rc.fg, rc.bg, 9, true))
          .child(div().flex_1())
      )
      .child(div().truncate().text_size(11.5).font_semibold().text_color(t.foreground).child(focusedClaim.title || focusedClaim.id))
      .when(Boolean(focusedClaim.oracle), (el) =>
        el.child(div().truncate().text_size(10).text_color(t.muted).child(`oracle: ${focusedClaim.oracle}`))
      )
      .child(
        h_flex()
          .gap(5)
          .items_center()
          .flex_wrap()
          .when(focusedClaim.paths && focusedClaim.paths.length > 0, (el) =>
            el.child(div().text_size(9.5).text_color(t.dim).child(`${focusedClaim.paths.length} path${focusedClaim.paths.length === 1 ? "" : "s"}`))
          )
          .child(div().flex_1())
          .child(btn(t, `${idPrefix}cl-brd`, "Board", false, (cx) => v.jumpToBoardItem(cx, focusedClaim.id)))
          .when(isLiveClaim && !isConfirming, (el) =>
            el.child(
              btn(t, `${idPrefix}cl-rel`, "Force release", false, (cx) => {
                v.confirmReleaseId = focusedClaim.id;
                cx.notify();
              })
            )
          )
          .when(isLiveClaim && isConfirming, (el) =>
            el
              .child(
                btn(t, `${idPrefix}cl-rel-ok`, "Confirm Force?", "danger", (cx) => {
                  v.confirmReleaseId = null;
                  v.act(cx, {
                    apiPath: `/api/board/${encodeURIComponent(focusedClaim.id)}/release`,
                    body: { status: "open", force: true },
                    cliFallback: ["board", "release", focusedClaim.id, "--status", "open", "--force"],
                  });
                })
              )
              .child(
                btn(t, `${idPrefix}cl-rel-no`, "Cancel", false, (cx) => {
                  v.confirmReleaseId = null;
                  cx.notify();
                })
              )
          )
          .when(!isLiveClaim, (el) =>
            el.child(
              btn(t, `${idPrefix}cl-reopen`, "Reopen", false, (cx) =>
                v.act(cx, {
                  apiPath: `/api/board/${encodeURIComponent(focusedClaim.id)}/release`,
                  body: { status: "open", force: true },
                  cliFallback: ["board", "release", focusedClaim.id, "--status", "open", "--force"],
                })
              )
            )
          )
          .when(focusedClaim.status === "verify" || focusedClaim.status === "needs-human", (el) =>
            el.child(
              btn(t, `${idPrefix}cl-done`, "Done", true, (cx) =>
                v.act(cx, {
                  apiPath: `/api/board/${encodeURIComponent(focusedClaim.id)}/release`,
                  body: { status: "done", force: true },
                  cliFallback: ["board", "release", focusedClaim.id, "--status", "done", "--force"],
                })
              )
            )
          )
      );
  }

  // State A4: focused pane is an Area Lead or Managed Task.
  if (focusedScope || focusedTask) {
    const isScope = Boolean(focusedScope);
    const badge = isScope ? (focusedScope.badge || (focusedScope.sub_depth >= 1 ? "LEAD" : "SCOPE")) : `TASK ${focusedTask.id}`;
    const label = isScope ? focusedScope.name : focusedTask.title;
    const fp = allPanes.find((p) => p.id === focusedHc) || { id: focusedHc, harness: (isScope ? focusedScope.harness : focusedTask.harness) || "agent", title: label };
    return h_flex()
      .id(`${idPrefix}role`)
      .px(8)
      .py(5)
      .gap(6)
      .items_center()
      .rounded(7)
      .bg(t.raised)
      .border_1()
      .border_color(isScope ? withAlpha(teal, "88", t.input) : t.input)
      .child(pill(`${idPrefix}role-p`, badge, isScope ? teal : t.muted, withAlpha(isScope ? teal : t.muted, "22", t.background), 9.5, true))
      .child(div().flex_1().min_w(0).truncate().text_size(11).font_medium().text_color(t.foreground).child(label || focusedHc))
      .when(isScope && Boolean(focusedScope.note), (el) =>
        el.child(btn(t, `${idPrefix}role-note`, "Note", false, (cx) => v.openNotePreview(cx, focusedScope.note, `Note: ${focusedScope.name}`)))
      )
      .child(btn(t, `${idPrefix}role-scr`, "Screen", false, (cx) => v.openPanePreview(cx, fp)))
      .child(btn(t, `${idPrefix}role-rl`, "Role…", false, () => v.openRolePicker(focusedHc, (isScope ? focusedScope.project : focusedTask.folder) || "", label || focusedHc)))
      .when(Boolean(focusedHc && focusedHc.startsWith("hc:")), (el) =>
        el.child(btn(t, `${idPrefix}role-mv`, "Move…", false, () => v.openMoveSpacePicker(focusedHc, (isScope ? focusedScope.project : focusedTask.folder) || "", label || focusedHc)))
      )
      .when(Boolean(primaryCoord), (el) =>
        el.child(btn(t, `${idPrefix}role-jmp`, leadCoord ? "→ Lead" : "→ Coord", false, () => v.focusPaneTarget((leadCoord || primaryCoord).pane)))
      );
  }

  // State B: plain agent-ops pane — stay ultra-slim so panes & actions stay front and center.
  const prog = (focusedPaneInfo && focusedPaneInfo.program && (focusedPaneInfo.program.key || focusedPaneInfo.program.name)) || "";
  const cwdShort = foc && foc.cwd ? shortPath(foc.cwd).replace(/\/+$/, "").split("/").pop() : "";
  const label = [focusedHc || "no pane", prog, cwdShort].filter(Boolean).join(" · ");
  const targetFolder = (foc && foc.cwd) || (allPanes.find((p) => p.id === focusedHc)?.folder) || "";
  const targetName = targetFolder ? shortPath(targetFolder).replace(/\/+$/, "").split("/").pop() : "";
  const fp = focusedHc ? (allPanes.find((p) => p.id === focusedHc) || { id: focusedHc, harness: prog || "terminal", folder: targetFolder }) : null;

  return h_flex()
    .id(`${idPrefix}plain`)
    .px(8)
    .py(4)
    .gap(5)
    .items_center()
    .rounded(6)
    .bg(t.raised)
    .border_1()
    .border_color(t.border)
    .child(div().size(6).flex_none().rounded(3).bg(t.dim))
    .child(div().flex_1().min_w(0).truncate().text_size(10.5).text_color(t.muted).child(label))
    .when(Boolean(fp), (el) =>
      el.child(btn(t, `${idPrefix}pl-scr`, "Screen", false, (cx) => v.openPanePreview(cx, fp)))
    )
    .when(Boolean(focusedHc), (el) =>
      el
        .child(btn(t, `${idPrefix}pl-rl`, "Role…", false, () => v.openRolePicker(focusedHc, targetFolder, label)))
        .when(Boolean(focusedHc.startsWith("hc:")), (e2) =>
          e2.child(btn(t, `${idPrefix}pl-mv`, "Move…", false, () => v.openMoveSpacePicker(focusedHc, targetFolder, label)))
        )
    )
    .when(Boolean(primaryCoord), (el) =>
      el
        .when(Boolean(focusedHc), (e2) =>
          e2.child(
            btn(
              t,
              `${idPrefix}pl-sub`,
              "+ Sub",
              false,
              (cx) =>
                v.act(cx, {
                  apiPath: "/api/coordinators/toggle",
                  body: {
                    pane: focusedHc,
                    active: true,
                    name: targetName,
                    project: targetFolder,
                    ...(leadCoord ? { parent: leadCoord.pane } : {}),
                  },
                }),
              offline
            )
          )
        )
        .child(btn(t, `${idPrefix}pl-jmp`, leadCoord ? "→ Lead" : "→ Coord", true, () => v.focusPaneTarget((leadCoord || primaryCoord).pane)))
    )
    .when(!primaryCoord && Boolean(focusedHc), (el) =>
      el.child(
        btn(
          t,
          `${idPrefix}pl-on`,
          "+ Coord",
          false,
          (cx) =>
            v.act(cx, {
              apiPath: "/api/coordinators/toggle",
              body: { pane: focusedHc, active: true, name: targetName, project: targetFolder },
            }),
          offline
        )
      )
    );
}

export function renderCoordCard(v, t, cx, opts = {}) {
  const allPanes = v.mergedFleet();
  const pendingCount = v.inbox.filter((x) => x.status === "pending").length;
  const blockedCount = v.tasks.filter((tk) => tk && (tk.has_dialog || tk.status === "blocked")).length;
  const activeTasks = v.tasks.filter((tk) => tk && (tk.status === "running" || tk.status === "waiting" || tk.status === "blocked")).length;
  const { activeScopes } = partitionScopeTasks(v.scopes, v.tasks);
  const { foc, focusedHc, focusedPaneInfo } = v.focusedPaneContext();
  const leadCoord = v.leadCoordinator();
  const primaryCoord = v.primaryCoordinator();
  const focusedCoord = focusedHc ? v.coordinators.find((c) => c && c.pane === focusedHc) : null;
  const focusedScope = focusedHc ? v.scopes.find((s) => s && s.pane === focusedHc) : null;
  const focusedTask = focusedHc ? v.tasks.find((tk) => tk && tk.pane === focusedHc) : null;
  const offline = !(v.serverInfo && v.serverInfo.url);
  const idPrefix = opts.idPrefix || "";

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
  const stageLabel = v.stageMode ? "Exit Stage" : "Stage View";
  const coordCount = v.coordinators.length;
  const kpiLine = `${coordCount} coord · ${activeScopes.length} leads · ${activeTasks} tasks · ${blockedCount} blocked · ${pendingCount} asks`;

  // State A1: actively viewing the global Lead Meta-Coordinator (router).
  if (focusedCoord && focusedCoord.lead) {
    const displayName = v.coordDisplayName(focusedCoord);
    return v_flex()
      .id(`${idPrefix}coord-card`)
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
          .child(div().flex_1().min_w(0).truncate().text_size(opts.wide ? 12.5 : 11.5).font_semibold().text_color(t.foreground).child(`${displayName || "Router"} · THIS PANE`))
          .when(!opts.wide, (el) => el.child(btn(t, `${idPrefix}open-mission-btn`, "★ Cockpit", false, () => v.openWorkspaceTab("router"))))
      )
      .child(div().truncate().text_size(10.5).text_color(t.muted).child(kpiLine))
      .child(
        h_flex()
          .gap(5)
          .flex_wrap()
          .items_center()
          .child(btn(t, `${idPrefix}coord-stage-btn`, stageLabel, v.stageMode && v.stagePane === focusedCoord.pane, (cx) => v.toggleStageMode(cx, focusedCoord.pane)))
          .when(Boolean(focusedCoord.note), (e2) =>
            e2.child(btn(t, `${idPrefix}coord-note-btn`, "Note", false, (cx) => v.openNotePreview(cx, focusedCoord.note, `Router Note: ${displayName}`)))
          )
          .child(
            btn(
              t,
              `${idPrefix}coord-unlead-btn`,
              "Unset Lead",
              false,
              (cx) => v.act(cx, { apiPath: "/api/coordinators/toggle", body: { pane: focusedCoord.pane, active: true, lead: false } }),
              offline
            )
          )
          .child(div().flex_1())
          .child(
            btn(
              t,
              `${idPrefix}coord-off-btn`,
              "Off",
              false,
              (cx) => {
                if (v.stageMode && v.stagePane === focusedCoord.pane) v.exitStageLayout();
                v.act(cx, { apiPath: "/api/coordinators/toggle", body: { pane: focusedCoord.pane, active: false } });
              },
              offline
            )
          )
      )
      .child(div().truncate().text_size(10).text_color(t.dim).child(`${focusedCoord.pane}${focusedCoord.project ? ` · ${shortPath(focusedCoord.project)}` : ""}`));
  }

  // State A2: actively viewing a Sub-Coordinator pane.
  if (focusedCoord) {
    const displayName = v.coordDisplayName(focusedCoord);
    const parentObj = focusedCoord.parent ? v.coordinators.find((x) => x && x.pane === focusedCoord.parent) : null;
    const canAttachLead = Boolean(leadCoord && leadCoord.pane !== focusedCoord.pane && focusedCoord.parent !== leadCoord.pane);
    return v_flex()
      .id(`${idPrefix}coord-card`)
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
          .child(div().flex_1().min_w(0).truncate().text_size(opts.wide ? 12.5 : 11.5).font_semibold().text_color(t.foreground).child(`${displayName || focusedCoord.pane} · THIS PANE`))
          .when(!opts.wide, (el) => el.child(btn(t, `${idPrefix}open-mission-btn`, "★ Cockpit", false, () => v.openWorkspaceTab("router"))))
      )
      .child(
        div()
          .truncate()
          .text_size(10.5)
          .text_color(t.muted)
          .child(focusedCoord.parent ? `↑ Reports to ${parentObj ? v.coordDisplayName(parentObj) : focusedCoord.parent} (${focusedCoord.parent})` : "Top-level workspace coordinator")
      )
      .child(
        h_flex()
          .gap(4)
          .flex_wrap()
          .items_center()
          .child(btn(t, `${idPrefix}coord-stage-btn`, stageLabel, v.stageMode && v.stagePane === focusedCoord.pane, (cx) => v.toggleStageMode(cx, focusedCoord.pane)))
          .child(
            btn(
              t,
              `${idPrefix}coord-setlead-btn`,
              "★ Set as Lead",
              true,
              (cx) => v.act(cx, { apiPath: "/api/coordinators/toggle", body: { pane: focusedCoord.pane, active: true, lead: true } }),
              offline
            )
          )
          .when(canAttachLead, (el) =>
            el.child(
              btn(
                t,
                `${idPrefix}coord-attach-btn`,
                "Attach → Lead",
                false,
                (cx) => v.act(cx, { apiPath: "/api/coordinators/toggle", body: { pane: focusedCoord.pane, active: true, parent: leadCoord.pane } }),
                offline
              )
            )
          )
          .when(Boolean(focusedCoord.parent), (el) =>
            el.child(
              btn(
                t,
                `${idPrefix}coord-detach-btn`,
                "Unlink Parent",
                false,
                (cx) => v.act(cx, { apiPath: "/api/coordinators/toggle", body: { pane: focusedCoord.pane, active: true, parent: "" } }),
                offline
              )
            )
          )
          .child(btn(t, `${idPrefix}coord-role-btn`, "Role…", false, () => v.openRolePicker(focusedCoord.pane, focusedCoord.project || targetFolder, displayName)))
          .when(Boolean(focusedCoord.pane && focusedCoord.pane.startsWith("hc:")), (el) =>
            el.child(btn(t, `${idPrefix}coord-move-btn`, "Move…", false, () => v.openMoveSpacePicker(focusedCoord.pane, focusedCoord.project || targetFolder, displayName)))
          )
          .when(Boolean(focusedCoord.note), (el) =>
            el.child(btn(t, `${idPrefix}coord-note-btn`, "Note", false, (cx) => v.openNotePreview(cx, focusedCoord.note, `Note: ${displayName}`)))
          )
          .child(div().flex_1())
          .child(
            btn(
              t,
              `${idPrefix}coord-off-btn`,
              "Clear Role",
              false,
              (cx) => {
                if (v.stageMode && v.stagePane === focusedCoord.pane) v.exitStageLayout();
                v.act(cx, { apiPath: "/api/coordinators/toggle", body: { pane: focusedCoord.pane, active: false } });
              },
              offline
            )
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
            .child(div().flex_1().min_w(0).truncate().text_size(10.5).font_semibold().text_color(t.foreground).child(`★ Lead Router: ${v.coordDisplayName(leadCoord)}`))
            .child(btn(t, `${idPrefix}coord-jump-lead-btn`, "→ Lead", true, () => v.focusPaneTarget(leadCoord.pane)))
        )
      );
  }

  let roleSummary = `Viewing: ${focusedLabel || "unfocused"} · Normal (silent hook)`;
  if (focusedScope) {
    roleSummary = `AREA LEAD (${focusedScope.name}) · ${focusedHc}`;
  } else if (focusedTask) {
    roleSummary = `MANAGED (${focusedTask.id}) · ${focusedHc}`;
  }

  // State B: coordinators exist elsewhere.
  if (primaryCoord) {
    const primaryIsLead = Boolean(leadCoord);
    const jumpColor = primaryIsLead ? gold : teal;
    const jumpTitle = primaryIsLead ? `★ Lead Router: ${v.coordDisplayName(leadCoord)}` : `★ Active Coord: ${v.coordDisplayName(primaryCoord)}`;
    const jumpBtnLabel = primaryIsLead ? "→ Lead" : "→ Jump";
    return v_flex()
      .id(`${idPrefix}coord-card`)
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
          .child(div().flex_1().min_w(0).truncate().text_size(10.5).text_color(t.muted).child(roleSummary))
          .when(!opts.wide, (el) => el.child(btn(t, `${idPrefix}open-mission-btn`, "★ Cockpit", false, () => v.openWorkspaceTab("router"))))
      )
      .when(Boolean(focusedHc), (el) =>
        el.child(
          h_flex()
            .gap(5)
            .flex_wrap()
            .child(
              btn(
                t,
                `${idPrefix}coord-add-sub-btn`,
                "+ Sub-Coord Here",
                false,
                (cx) =>
                  v.act(cx, {
                    apiPath: "/api/coordinators/toggle",
                    body: {
                      pane: focusedHc,
                      active: true,
                      name: targetName,
                      project: targetFolder,
                      ...(leadCoord ? { parent: leadCoord.pane } : {}),
                    },
                  }),
                offline
              )
            )
            .child(
              btn(
                t,
                `${idPrefix}coord-make-lead-btn`,
                "★ Make Lead",
                false,
                (cx) =>
                  v.act(cx, {
                    apiPath: "/api/coordinators/toggle",
                    body: { pane: focusedHc, active: true, lead: true, name: targetName, project: targetFolder },
                  }),
                offline
              )
            )
            .child(btn(t, `${idPrefix}coord-role-picker-btn`, "Role…", false, () => v.openRolePicker(focusedHc, targetFolder, focusedLabel)))
            .when(Boolean(focusedHc.startsWith("hc:")), (el) =>
              el.child(btn(t, `${idPrefix}coord-move-btn`, "Move…", false, () => v.openMoveSpacePicker(focusedHc, targetFolder, focusedLabel)))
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
              .child(div().flex_1().min_w(0).truncate().text_size(11).font_semibold().text_color(t.foreground).child(jumpTitle))
              .child(btn(t, `${idPrefix}coord-jump-btn`, jumpBtnLabel, true, () => v.focusPaneTarget(primaryCoord.pane)))
          )
          .child(
            h_flex()
              .gap(5)
              .items_center()
              .child(btn(t, `${idPrefix}coord-stage-btn`, stageLabel, v.stageMode && v.stagePane === primaryCoord.pane, (cx) => v.toggleStageMode(cx, primaryCoord.pane)))
              .child(div().flex_1())
              .child(
                btn(
                  t,
                  `${idPrefix}coord-off-btn`,
                  "Off",
                  false,
                  (cx) => {
                    if (v.stageMode && v.stagePane === primaryCoord.pane) v.exitStageLayout();
                    v.act(cx, { apiPath: "/api/coordinators/toggle", body: { pane: primaryCoord.pane, active: false } });
                  },
                  offline
                )
              )
          )
      )
      .child(div().truncate().text_size(10).text_color(t.dim).child(kpiLine));
  }

  // State C: no coordinators active (shown inside Router sidebar & Router Cockpit).
  return v_flex()
    .id(`${idPrefix}coord-card`)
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
            .min_w(0)
            .truncate()
            .text_size(opts.wide ? 12.5 : 11.5)
            .font_semibold()
            .text_color(t.muted)
            .child(focusedScope || focusedTask ? roleSummary : `○ Off · ${focusedLabel || targetPaneId || "no pane"}`)
        )
        .when(!opts.wide, (el) => el.child(btn(t, `${idPrefix}open-mission-btn`, "★ Cockpit", false, () => v.openWorkspaceTab("router"))))
    )
    .child(div().truncate().text_size(10.5).text_color(t.muted).child(kpiLine))
    .when(Boolean(targetPaneId), (el) =>
      el.child(
        h_flex()
          .gap(5)
          .flex_wrap()
          .child(
            btn(
              t,
              `${idPrefix}coord-lead-on-btn`,
              `★ Start as Lead Router (${targetPaneId})`,
              true,
              (cx) =>
                v.act(cx, {
                  apiPath: "/api/coordinators/toggle",
                  body: { pane: targetPaneId, active: true, lead: true, name: targetName, project: targetFolder },
                }),
              offline
            )
          )
          .child(
            btn(
              t,
              `${idPrefix}coord-on-btn`,
              "Turn On Coord",
              false,
              (cx) =>
                v.act(cx, {
                  apiPath: "/api/coordinators/toggle",
                  body: { pane: targetPaneId, active: true, name: targetName, project: targetFolder },
                }),
              offline
            )
          )
          .when(Boolean(targetPaneId.startsWith("hc:")), (el) =>
            el.child(btn(t, `${idPrefix}coord-move-btn`, "Move…", false, () => v.openMoveSpacePicker(targetPaneId, targetFolder, focusedLabel)))
          )
      )
    );
}

export function renderPaneRow(v, t, cx, fp, opts = {}) {
  const isHc = fp.id && fp.id.startsWith("hc:");
  const isCoord = v.coordinators.some((c) => c.pane === fp.id);
  const claim = v.claimByPaneMap()[fp.id] || null;
  const label = paneDisplayTitle(fp);
  const showCoordToggle = opts.showCoordToggle !== false;
  const offline = !(v.serverInfo && v.serverInfo.url);
  const keyPrefix = opts.keyPrefix || "";
  const gold = t.ansi3 || t.working || t.accent;
  const stColor = claim ? boardStatusColor(claim.status, t) : t.muted;
  const st = shortPaneStatus(fp.status);
  const railColor = paneStatusColor(st.badge, t);
  const statusFg = st.badge === "blocked" ? (t.red || t.blocked || t.accent) : st.badge === "working" ? gold : st.badge === "done" ? (t.done || t.ansi2 || t.muted) : t.muted;
  const claimPrefix = claim
    ? claim.liveClaim
      ? "CLAIM"
      : claim.status === "needs-human"
      ? "NEEDS HUMAN"
      : claim.status === "failed"
      ? "FAILED"
      : claim.status === "verify"
      ? "VERIFY"
      : "SPEC"
    : "";
  const claimText = claim ? `${claimPrefix} ${claim.id}${claim.extraCount > 0 ? ` +${claim.extraCount}` : ""}` : "";

  return h_flex()
    .id(`fleet-${keyPrefix}${fp.id}`)
    .p(opts.compact ? 6 : 8)
    .gap(7)
    .items_stretch()
    .rounded(7)
    .bg(t.raised)
    .border_1()
    .border_color(v.previewPane?.id === fp.id ? t.accent : t.input)
    .cursor_pointer()
    .on_click((_e, cx) => v.openPanePreview(cx, fp))
    .child(div().w(3).flex_none().rounded(2).bg(railColor))
    .child(
      v_flex()
        .flex_1()
        .min_w(0)
        .gap(4)
        .child(
          h_flex()
            .gap(5)
            .items_center()
            .child(div().flex_1().min_w(0).truncate().text_size(11.5).font_medium().text_color(t.foreground).child(`${label} · ${fp.harness}`))
            .when(isCoord, (el) =>
              el.child(pill(`${keyPrefix}meta-${fp.id}`, "META", t.background, gold, 9, true))
            )
            .when(Boolean(claim), (el) =>
              el.child(pill(`${keyPrefix}clm-${fp.id}`, claimText, stColor, withAlpha(stColor, "24", t.background), 9, true))
            )
            .child(div().flex_none().px(5).py(1).rounded(4).bg(t.background).text_size(9.5).text_color(statusFg).child(st.badge))
        )
        .when(Boolean(st.detail), (el) =>
          el.child(div().min_w(0).truncate().text_size(10).text_color(t.muted).child(st.detail))
        )
        .child(
          h_flex()
            .gap(4)
            .items_center()
            .child(div().flex_1().min_w(0).truncate().text_size(10).text_color(t.dim).child([fp.folder ? shortPath(fp.folder) : "", shortPaneId(fp.id)].filter(Boolean).join(" · ")))
            .when(isHc, (el) =>
              el
                .child(btn(t, `ff-${keyPrefix}${fp.id}`, "Focus", false, () => v.focusPaneTarget(fp.id)))
                .child(btn(t, `fp-${keyPrefix}${fp.id}`, "Peek", false, () => v.peekPaneTarget(fp.id)))
            )
            .when(Boolean(opts.wide), (el) =>
              el
                .child(btn(t, `rl-${keyPrefix}${fp.id}`, "Role…", false, () => v.openRolePicker(fp.id, fp.folder || "", label)))
                .when(isHc, (e2) =>
                  e2.child(btn(t, `mv-${keyPrefix}${fp.id}`, "Move…", false, () => v.openMoveSpacePicker(fp.id, fp.folder || "", label)))
                )
            )
            .when(showCoordToggle, (el) =>
              el.child(
                btn(
                  t,
                  `fc-${keyPrefix}${fp.id}`,
                  isCoord ? "Clear Role" : "Coord",
                  false,
                  (cx) =>
                    v.act(cx, {
                      apiPath: "/api/coordinators/toggle",
                      body: { pane: fp.id, active: !isCoord, project: fp.folder || "" },
                    }),
                  offline
                )
              )
            )
        )
    );
}

export function renderPulse(v, t, cx) {
  const p = v.pulse;
  if (!v.serverInfo || !v.serverInfo.url) {
    return div().p(12).rounded(8).bg(t.raised).text_size(11.5).text_color(t.dim).child("Local SSE server is offline; Pulse telemetry requires http://127.0.0.1:7509.");
  }
  if (!p) {
    return v_flex()
      .gap(8)
      .child(div().p(12).rounded(8).bg(t.raised).text_size(11.5).text_color(t.dim).child(v.pulseLoading ? "Loading local telemetry..." : "No telemetry loaded yet."))
      .child(btn(t, "pulse-load-btn", "Load Telemetry", false, (cx) => v.refreshPulse(cx)));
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
        .child(btn(t, "pulse-refresh-btn", v.pulseLoading ? "..." : "Reload", false, (cx) => v.refreshPulse(cx)))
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
                .child(div().flex_1().min_w(0).truncate().text_color(t.foreground).child(c.cmd))
                .child(div().w(34).text_color(t.muted).child(String(c.count)))
                .child(div().w(30).text_color(c.errors > 0 ? (t.red || t.blocked || t.accent) : t.dim).child(String(c.errors)))
                .child(div().w(44).text_color(t.dim).child(`${c.p95_ms}ms`))
            )
          )
      )
    );
}
