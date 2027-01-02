---
type: Playbook
title: AFK Web Inbox, Herdr Mod, and agent-ops Cutover
description: Run harness-ops ui on Herdr Mobile, install the Herdr desktop GPUI mod, expose harness-ops serve at ops.3cxo.work, and complete the post-push dotfiles cutover for agent-ops.
tags: [playbook, herdr, web, cloudflare, pocket-id, agent-ops]
status: stable
generated: { by: agy/gemini-4-neon, at: '2026-12-18T01:10:00+07:00' }
sources:
  - id: herdr-mod
    resource: herdr-mod/termctl-inbox/main.js
    title: Native Herdr desktop GPUI mod
  - id: web-server
    resource: internal/web/server.go
    title: AFK Web Inbox server and auth flags
---

# 1. Herdr Desktop App Mod & Hook Config

Install both native GPUI mods (`termctl-inbox` side panel and `termctl-pane` header) under `~/.config/herdr-app/mods/`, derive a personal `layouts/termctl.json` from your current `layouts/main.json` (read-only), and switch Herdr to it:

```sh
harness-ops herdr-mod install --layout --switch
harness-ops herdr-mod status
herdr-app check ~/.config/herdr-app/mods/termctl-inbox
herdr-app check ~/.config/herdr-app/mods/termctl-pane
harness-ops hook config   # print embedded hooks.json for Claude Code / hordo
```

- `herdr-mod layout [--name termctl] [--from main] [--width 360] [--dry-run] [--force] [--switch]` updates only the personal layout file and refuses shipped names (`main`, `terminals`, `win98`). Pass `--force` to back up and refresh after Herdr updates `main.json`.
- `herdr-mod status` reports read-only drift (`up to date`, `out of date — main.json updated`, or `installed (custom)`).
- `termctl-inbox` automatically adapts its sidebar lens (`Ops` / `Router` / `Factory` / `Pulse`, auto-detected with manual pin + `Auto` reset) and opens full-width workspaces (`Ops Deck`, `Router Cockpit`, `Factory Board`, `Pulse`) on demand via `tab.new`; `termctl-pane` displays clickable Factory claim pills (`CLAIM <id> · <ttl>`) alongside coordinator and scope badges.
- `termctl-inbox` automatically checks `<stateRoot>/serve.json` and starts a singleton loopback SSE server (`harness-ops serve ensure --json`) when needed.[^herdr-mod]
- **Herdr Routing Tree `Detach` & drag-and-drop reparenting:** child `SUB-COORD` cards show a 1-click `Detach` button (`POST /api/coordinators/toggle` with `parent: ""`), non-lead coordinator cards and active scope cards show a `⋮⋮` drag grip (`on_mouse_down` + root `on_window_mouse_up`) to reparent onto any non-descendant coordinator or drop onto `↑ Drop here to Detach to Root`.
- **Herdr auto-arrange, role, and move-to-space palette (`Cmd+Shift+P` & hotkey):** `termctl-inbox/mod.json` registers `palette` commands for layout arrangement (`arrange-cycle`, `arrange-main-left`, `arrange-main-top`, `arrange-tiled`, `arrange-focus-left`, `arrange-columns`, `arrange-rows`, `arrange-prioritize`), navigation/hygiene (`toggle-stage`, `open-router`, `open-ops`, `open-factory`, `lens-auto`, `jump-parent`, `jump-coord`, `next-pending`, `archive-settled`, `run-gc`), focused-pane role/attach actions (`role-picker`, `role-lead`, `role-sub-coord`, `role-coord`, `role-area-lead`, `attach-folder`, `attach-lead`, `role-off`, `adopt-tab`, `toggle-auto-role`), and live cross-space pane movement (`move-space`, `move-space-next`, `move-space-prev`, `move-space-new`). `role_dialog.js` opens a 2×2-card `openOverlay({ kind: "dialog", width: 500 })` modal backed by `/api/panes/context`, `/api/panes/role`, `/api/panes/attach`, `/api/panes/adopt-batch`, and `/api/config/auto-role`. `move_space.js` moves live terminals across same-machine spaces via `terminal.park` + `space.select` + `terminal.keep` *(with stranded-terminal recovery and New Tab / Split Right / Split Down placement)* and supports creating a new space directly. `termctl-pane` opens both dialogs from coordinator badges or the hovered `Move` / `Role` micro-pills; `↑ Parent` jumps directly to the parent coordinator. Bind in `~/.config/herdr-app/keys.json` under `"global"`, e.g. `"ctrl-cmd-l": "termctl-inbox.arrange-cycle"`.

# Rex Command Palette Plugin (`rex-mod`)

Install the embedded `rex-mod/termctl.lua` module into `~/.config/rex/` (respecting `$REX_CONFIG` and `$XDG_CONFIG_HOME`):

```sh
harness-ops rex-mod install --wire --reload   # add --bind for default alt+cmd+r/i/g shortcuts
harness-ops rex-mod status                    # check termctl.lua drift, init.lua wiring, and rex CLI
```

`termctl.lua` defines `18` custom actions (`termctl_role_menu`, `termctl_make_lead`, `termctl_make_sub_coord`, `termctl_make_coord`, `termctl_make_area_lead`, `termctl_attach_folder`, `termctl_attach_lead`, `termctl_attach_pick`, `termctl_role_off`, `termctl_adopt_window`, `termctl_move_window`, `termctl_break_window`, `termctl_toggle_auto_role`, `termctl_jump_parent`, `termctl_jump_lead`, `termctl_fleet`, `termctl_inbox`, `termctl_gc`) using `rex.action`, `rex.ui.pick`, `rex.ui.input`, `rex.session.move_block`, and `rex.exec` calling `harness-ops role ... --json`. All `rex.ui.*` prompts run directly inside `run()` bodies (never inside `pcall`/`xpcall`).

# Archive & Retention GC

Archive finished tasks and inactive scopes without closing any live pane, and keep registries tidy automatically:

```sh
harness-ops task archive <id>             # archive one finished task (add --force for running; no backend needed)
harness-ops task archive --settled        # archive all done/lost tasks (keeps failed/exited visible until dismissed or 7d GC)
harness-ops scope archive <name|sID>      # end a scope's lease and mark it dropped without closing its pane (no backend needed)
harness-ops detach <scope> --force        # drop any active or foreign scope without closing its pane (works with Sender == nil)
harness-ops state gc --dry-run            # preview 3-stage GC across all live backends (dead >60s, archive >7d, purge >30d)
harness-ops state gc --archive-settled    # also archive all currently settled (done/lost) tasks & unbound scopes
harness-ops config set gc-archive-after 7d
harness-ops config set gc-purge-after 30d # accepts h, d, w, mo, or off (picked up live by serve)
```

`harness-ops serve` reads `gc-archive-after` / `gc-purge-after` live and runs Stages 2 & 3 automatically every `6h` inside the existing daemon (no extra cron or service). It also runs a lightweight Stage-1 live-liveness GC loop (`LiveGCInterval = 30s`, `OnlyReferencedBackends: true`, `RunGCContext` cancelled immediately on `serve` shutdown) after a `5s` startup delay to detect live and confirmed-stopped backends (including crashed iTerm2 and stopped `tmux` servers) and prune dead coordinators, leads, leases, and created panes automatically; `hc` stays safe across `hc server restart` and prunes only after its socket stays unreachable past `unreachableTTL` (`10m`), without rewriting `registry.json` when nothing changed. In Herdr (`Ops` sidebar and `Ops Deck`), settled (`done`/`lost`) tasks fold under `▸ FINISHED (N)` with `Archive all` + `Cancel` and per-task `Archive` buttons, unclosed `failed`/`exited` tasks stay visible with 1-click `Archive`, inactive scopes fold under `▸ INACTIVE LEADS (N)`, active scope cards show `Detach` (2-click confirm + `Cancel`), and `GC` triggers `POST /api/state/gc`.

# 2. Herdr Mobile via kept `hc` pane

Start `harness-ops ui` inside a kept `hc` terminal so it survives window closes and fits Herdr Mobile's narrow terminal view:

```sh
hc run --bg --keep --name inbox harness-ops ui
```

The TUI switches automatically to a stacked single-column layout below 92 columns.

# 3. Exposing the AFK Web Inbox at `ops.3cxo.work`

Run `harness-ops serve` bound to loopback (with a token or trusted reverse-proxy header):[^web-server]

```sh
harness-ops serve --listen 127.0.0.1:7509 --token "<random-secret>"
```

Recommended exposure options (zero new `3cxo` VPS RAM required with Cloudflare Tunnel):

1. **Cloudflare Tunnel + Cloudflare Access / Pocket ID (`id.3cxo.work`):**
   - Point `ops.3cxo.work` in Cloudflare Tunnel (`cloudflared tunnel run`) to `http://127.0.0.1:7509`.
   - Gate `ops.3cxo.work` with Cloudflare Access (Pocket ID OIDC provider, group `3cxo-admin`), or pass `--trust-proxy-header Cf-Access-Authenticated-User-Email` (only when traffic reaches `127.0.0.1:7509` strictly through the authenticated tunnel).
2. **Optional Telegram ping on `harness-ops ask`:**
   ```sh
   harness-ops config set web-url https://ops.3cxo.work
   harness-ops config set notify-cmd 'curl -fsS -X POST "https://api.telegram.org/bot$TG_BOT/sendMessage" -d chat_id="$TG_CHAT" --data-urlencode "text=[$TERMCTL_ASK_RISK] $TERMCTL_ASK_TITLE — $TERMCTL_WEB_URL"'
   ```

# 4. Post-push cutover for split skills in dotfiles

After pushing `termctl` to GitHub (`git push origin main`), switch `hordo`/`ccp` to track all three split skills from `samhvw8/termctl` instead of a static `~/.dotfiles` copy:

```sh
cd ~/.dotfiles
mise run dot:destroy ~/.ccp/hub/skills/agent-ops
hordo source install samhvw8/termctl skills/agent-ops --link .
hordo source install samhvw8/termctl skills/meta-coordinator --link .
hordo source install samhvw8/termctl skills/software-factory --link .
hordo omp sync && hordo opencode sync && hordo agy sync && hordo codex sync && hordo pi sync
mise run dot:push
```

[^herdr-mod]: herdr-mod/termctl-inbox/main.js
[^web-server]: internal/web/server.go
