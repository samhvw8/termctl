import { View, div } from "gpui-kit";
import { v_flex, h_flex, InputState, Input } from "gpui-base";
import { exec, watchFolder, theme, home, checking, notify, setBadge, run } from "herdr";

function shortPath(p) {
  if (!p) return "";
  const h = home();
  return p === h ? "~" : p.startsWith(h + "/") ? "~" + p.slice(h.length) : p;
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

export default class TermctlInbox extends View {
  init(_props, cx) {
    this.tab = "inbox"; // "inbox" | "board" | "fleet"
    this.inbox = [];
    this.board = [];
    this.fleet = [];
    this.loading = false;
    this.err = null;
    this.seenPending = new Set();
    this.initialized = false;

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

    this.refresh(cx);
    const stateDir = `${home()}/.local/state/termctl`;
    cx.spawn(async (cx) => {
      for (;;) {
        try {
          await watchFolder(stateDir);
          await this.refreshNow(cx);
        } catch {
          break;
        }
      }
    });
  }

  async runOps(args) {
    const localBin = `${home()}/.local/bin/harness-ops`;
    const localRes = await exec(localBin, args, { timeout: 8000 });
    if (localRes && localRes.code === 0) return localRes;
    if (localRes && localRes.code !== 127 && !String(localRes.stderr || "").includes("unknown command")) {
      return localRes;
    }
    return exec("harness-ops", args, { timeout: 8000 });
  }

  refresh(cx) {
    cx.spawn(async (cx) => {
      await this.refreshNow(cx);
    });
  }

  parseJSON(raw, fallback) {
    try {
      return JSON.parse(raw);
    } catch (_) {
      return fallback;
    }
  }

  async refreshNow(cx) {
    if (this.loading) return;
    this.loading = true;
    cx.notify();
    try {
      const [inRes, bdRes, flRes] = await Promise.all([
        this.runOps(["inbox", "ls", "--json"]),
        this.runOps(["board", "ls", "--json"]),
        this.runOps(["ls", "--all", "--json"]),
      ]);

      if (inRes.code === 0 && inRes.stdout) {
        this.inbox = this.parseJSON(inRes.stdout, this.inbox);
      }
      if (bdRes.code === 0 && bdRes.stdout) {
        this.board = this.parseJSON(bdRes.stdout, this.board);
      }
      if (flRes.code === 0 && flRes.stdout) {
        this.fleet = this.parseJSON(flRes.stdout, this.fleet);
      }
      const failed = [inRes, bdRes, flRes].find((r) => r && r.code !== 0);
      this.err = failed ? (failed.stderr || "harness-ops error") : null;

      const pending = this.inbox.filter((x) => x.status === "pending");
      setBadge(pending.length > 0 ? String(pending.length) : null);

      if (this.initialized) {
        for (const item of pending) {
          if (!this.seenPending.has(item.id)) {
            notify({
              title: item.source === "dialog" ? `Dialog: ${item.title}` : `Inbox: ${item.title}`,
              body: item.summary || `${item.risk} · ${item.backend || "agent"}`,
              level: item.risk === "high" || item.source === "dialog" ? "warning" : "info",
              timeout: 6000,
            });
          }
        }
      }
      this.seenPending = new Set(pending.map((x) => x.id));
      this.initialized = true;
    } catch (e) {
      this.err = String(e);
    } finally {
      this.loading = false;
      cx.notify();
    }
  }

  act(cx, args) {
    cx.spawn(async (cx) => {
      const res = await this.runOps(args);
      if (res.code !== 0) {
        this.err = res.stderr || res.stdout || `exit ${res.code}`;
      } else {
        this.err = null;
      }
      await this.refreshNow(cx);
    });
  }

  submitReply(cx) {
    const id = this.replyTarget;
    const text = (this.replyText || "").trim();
    if (!id || !text) return;
    this.replyTarget = null;
    this.replyText = "";
    this.replyInput.set_value("");
    this.act(cx, ["inbox", "reply", id, "--text", text, "--by", "herdr"]);
  }

  openPane(cx, fp) {
    if (fp.id && fp.id.startsWith("hc:")) {
      const termAddr = fp.id.slice(3);
      run("pane.focus", { terminal: termAddr });
      return;
    }
    this.previewPane = fp;
    this.previewLines = ["Loading..."];
    cx.notify();
    cx.spawn(async (cx) => {
      const res = await this.runOps(["read", fp.id, "-n", "25"]);
      if (res.code === 0) {
        this.previewLines = (res.stdout || "").split("\n").slice(-24);
      } else {
        this.previewLines = [res.stderr || `exit ${res.code}`];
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
      const res = await this.runOps(["inbox", "send", fp.id, text]);
      if (res.code !== 0) {
        this.err = res.stderr || `exit ${res.code}`;
      } else {
        const readRes = await this.runOps(["read", fp.id, "-n", "25"]);
        if (readRes.code === 0) {
          this.previewLines = (readRes.stdout || "").split("\n").slice(-24);
        }
      }
      cx.notify();
    });
  }

  btn(t, id, label, primary, onClick) {
    return h_flex()
      .id(id)
      .h(26)
      .px(9)
      .items_center()
      .rounded(6)
      .border_1()
      .border_color(primary ? (t.solid || t.accent) : t.input)
      .bg(primary ? (t.solid || t.accent) : t.raised)
      .text_color(primary ? (t.solid_foreground || t.foreground) : t.foreground)
      .text_size(11.5)
      .font_medium()
      .cursor_pointer()
      .hover((s) => s.opacity(0.86))
      .on_click((e, cx) => {
        e.stop_propagation?.();
        onClick(cx);
      })
      .child(label);
  }

  renderTabs(t, cx) {
    const pendingCount = this.inbox.filter((x) => x.status === "pending").length;
    const tabs = [
      { id: "inbox", label: `Inbox (${pendingCount})` },
      { id: "board", label: `Factory (${this.board.length})` },
      { id: "fleet", label: `Fleet (${this.fleet.length})` },
    ];
    return h_flex()
      .gap(6)
      .items_center()
      .children(
        tabs.map((tab) => {
          const active = this.tab === tab.id;
          return h_flex()
            .id(`tab-${tab.id}`)
            .h(26)
            .px(10)
            .items_center()
            .rounded(6)
            .when(active, (el) => el.bg(t.raised).border_1().border_color(t.accent))
            .text_color(active ? t.foreground : t.dim)
            .text_size(12)
            .font_medium()
            .cursor_pointer()
            .on_click((_e, cx) => {
              this.tab = tab.id;
              cx.notify();
            })
            .child(tab.label);
        })
      );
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
        const card = v_flex()
          .id(`card-${it.id}`)
          .p(10)
          .gap(6)
          .rounded(8)
          .bg(t.raised)
          .border_1()
          .border_color(isDlg ? (t.red || t.accent) : t.input)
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
                  .text_size(10.5)
                  .font_semibold()
                  .child(isDlg ? "DIALOG" : (it.risk || "med").toUpperCase())
              )
              .child(div().flex_1().text_size(13).font_semibold().text_color(t.foreground).child(it.title))
          )
          .child(
            div()
              .text_size(11)
              .text_color(t.dim)
              .child([it.backend, it.harness, shortPath(it.project)].filter(Boolean).join(" · "))
          );

        if (it.summary) {
          card.child(div().text_size(12).text_color(t.muted).child(it.summary));
        }

        if (isDlg) {
          card.child(
            h_flex()
              .pt(4)
              .gap(6)
              .child(this.btn(t, `dlg-1-${it.id}`, "1 · Allow", true, (cx) =>
                this.act(cx, ["inbox", "answer", it.dialog.target, "1", "--expect", it.dialog.fingerprint])
              ))
              .child(this.btn(t, `dlg-2-${it.id}`, "2 · Alt", false, (cx) =>
                this.act(cx, ["inbox", "answer", it.dialog.target, "2", "--expect", it.dialog.fingerprint])
              ))
              .child(this.btn(t, `dlg-x-${it.id}`, "Deny", false, (cx) =>
                this.act(cx, ["inbox", "deny", it.dialog.target, "--expect", it.dialog.fingerprint])
              ))
          );
        } else if (ask) {
          if (ask.artifact) {
            card.child(
              h_flex()
                .pt(2)
                .gap(6)
                .items_center()
                .child(div().flex_1().text_size(11).text_color(t.accent).child(shortPath(ask.artifact)))
                .child(this.btn(t, `art-${it.id}`, "Open", false, (_cx) => {
                  exec("open", [ask.artifact]);
                }))
            );
          }
          if (ask.options && ask.options.length > 0) {
            card.child(
              v_flex().pt(4).gap(5).children(
                ask.options.map((opt) =>
                  this.btn(t, `opt-${it.id}-${opt.key}`, `${opt.key}. ${opt.label}${opt.recommended ? " *" : ""}`, Boolean(opt.recommended), (cx) =>
                    this.act(cx, ["inbox", "reply", it.id, "--pick", opt.key, "--by", "herdr"])
                  )
                )
              )
            );
          }
          const row = h_flex().pt(4).gap(6);
          if (!ask.options || ask.options.length === 0) {
            row.child(this.btn(t, `app-${it.id}`, "Approve", true, (cx) =>
              this.act(cx, ["inbox", "reply", it.id, "--approve", "--by", "herdr"])
            ));
            row.child(this.btn(t, `rej-${it.id}`, "Reject", false, (cx) =>
              this.act(cx, ["inbox", "reply", it.id, "--reject", "--by", "herdr"])
            ));
          }
          row.child(this.btn(t, `rep-${it.id}`, "Reply...", false, (cx) => {
            this.replyTarget = this.replyTarget === it.id ? null : it.id;
            this.replyText = "";
            this.replyInput.set_value("");
            if (this.replyTarget) this.replyInput.focus();
            cx.notify();
          }));
          row.child(this.btn(t, `dis-${it.id}`, "Dismiss", false, (cx) =>
            this.act(cx, ["inbox", "dismiss", it.id, "--by", "herdr"])
          ));
          card.child(row);

          if (this.replyTarget === it.id) {
            card.child(
              h_flex()
                .pt(4)
                .gap(6)
                .child(
                  Input.new(this.replyInput)
                    .flex_1()
                    .h(28)
                    .px(8)
                    .rounded(6)
                    .border_1()
                    .border_color(t.accent)
                    .bg(t.background)
                    .text_size(12)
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
    if (this.board.length === 0) {
      return div().p(16).text_size(12.5).text_color(t.dim).child("No active specs on the factory board.");
    }
    return v_flex().gap(10).children(
      this.board.map((it) => {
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
              .child(div().px(6).py(1).rounded(4).bg(t.background).text_color(t.accent).text_size(10.5).font_semibold().child(it.status))
              .child(div().flex_1().text_size(13).font_semibold().text_color(t.foreground).child(it.title))
              .child(div().text_size(10.5).text_color(t.dim).child(it.id))
          )
          .child(div().text_size(11).text_color(t.muted).child(`oracle: ${it.oracle}`));
        if (it.paths && it.paths.length > 0) {
          card.child(div().text_size(11).text_color(t.dim).child(`paths: ${it.paths.join(", ")}`));
        }
        if (it.claim) {
          card.child(div().text_size(11).text_color(t.working || t.accent).child(`claimed by ${it.claim.owner} (${ttlText(it.claim)} left)`));
        }
        card.child(
          h_flex()
            .pt(4)
            .gap(6)
            .child(this.btn(t, `rel-${it.id}`, "Release Open", false, (cx) =>
              this.act(cx, ["board", "release", it.id, "--status", "open", "--force"])
            ))
            .child(this.btn(t, `done-${it.id}`, "Mark Done", true, (cx) =>
              this.act(cx, ["board", "release", it.id, "--status", "done", "--force"])
            ))
        );
        return card;
      })
    );
  }

  renderFleet(t, cx) {
    if (this.fleet.length === 0) {
      return div().p(16).text_size(12.5).text_color(t.dim).child("No live terminal panes found.");
    }
    const list = v_flex().gap(8).children(
      this.fleet.map((fp) => {
        const label = fp.label || fp.title || fp.harness;
        const isHc = fp.id && fp.id.startsWith("hc:");
        return h_flex()
          .id(`fleet-${fp.id}`)
          .p(9)
          .gap(8)
          .items_center()
          .rounded(8)
          .bg(t.raised)
          .border_1()
          .border_color(this.previewPane?.id === fp.id ? t.accent : t.input)
          .cursor_pointer()
          .on_click((_e, cx) => this.openPane(cx, fp))
          .child(
            v_flex()
              .flex_1()
              .gap(2)
              .child(div().text_size(12.5).font_medium().text_color(t.foreground).child(`${label} · ${fp.harness}`))
              .child(div().text_size(10.5).text_color(t.dim).child(`${fp.id} · ${shortPath(fp.folder)}`))
          )
          .child(
            div()
              .px(6)
              .py(2)
              .rounded(4)
              .bg(t.background)
              .text_size(10.5)
              .text_color(t.muted)
              .child(isHc ? `focus · ${fp.status}` : fp.status || "idle")
          );
      })
    );

    if (!this.previewPane) return list;

    return v_flex()
      .gap(10)
      .child(list)
      .child(
        v_flex()
          .p(10)
          .gap(6)
          .rounded(8)
          .bg(t.background)
          .border_1()
          .border_color(t.input)
          .child(
            h_flex()
              .items_center()
              .child(div().flex_1().text_size(11.5).font_semibold().text_color(t.foreground).child(`Screen: ${this.previewPane.id}`))
              .child(this.btn(t, "close-preview", "Close", false, (cx) => {
                this.previewPane = null;
                this.previewLines = [];
                cx.notify();
              }))
          )
          .child(
            v_flex()
              .gap(1)
              .children(this.previewLines.map((line) => div().text_size(10.5).text_color(t.muted).child(line || " ")))
          )
          .child(
            h_flex()
              .pt(4)
              .gap(6)
              .child(
                Input.new(this.sendInput)
                  .flex_1()
                  .h(28)
                  .px(8)
                  .rounded(6)
                  .border_1()
                  .border_color(t.input)
                  .bg(t.raised)
                  .text_size(12)
                  .text_color(t.foreground)
              )
              .child(this.btn(t, "fleet-send", "Send", true, (cx) => this.submitPaneSend(cx)))
          )
      );
  }

  render(cx) {
    const t = theme();
    return v_flex()
      .id("termctl-inbox-root")
      .size_full()
      .min_h(0)
      .p(12)
      .gap(10)
      .bg(t.background)
      .text_color(t.foreground)
      .child(
        h_flex()
          .items_center()
          .gap(8)
          .child(div().flex_1().child(this.renderTabs(t, cx)))
          .child(this.btn(t, "refresh-btn", this.loading ? "..." : "Refresh", false, (cx) => this.refresh(cx)))
      )
      .when(Boolean(this.err), (el) =>
        el.child(div().p(8).rounded(6).bg(t.raised).text_size(11.5).text_color(t.red || t.accent).child(this.err))
      )
      .child(
        div()
          .flex_1()
          .min_h(0)
          .overflow_y_scrollbar()
          .child(
            this.tab === "inbox"
              ? this.renderInbox(t, cx)
              : this.tab === "board"
              ? this.renderBoard(t, cx)
              : this.renderFleet(t, cx)
          )
      );
  }
}
