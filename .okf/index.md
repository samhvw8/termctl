---
okf_version: '0.3'
---

# termctl

Terminal driver with backends, plus harness-ops for coding-agent TUIs.

* [Getting started](getting-started.md) - reading order.
* [Architecture: two layers](architecture/layers.md) - Layer 1 terminals, Layer 2 harnesses, the message flow.
* [Architecture: backends](architecture/backends.md) - the interface and state of each backend.
* [Architecture: harness profiles](architecture/harness-profiles.md) - input parsing, calibration, the idle rule.
* [Architecture: tasks and pane safety](architecture/tasks.md) - the registry, notifications, guards, close rules.
* [Architecture: the journal](architecture/journal.md) - the long-term log, project folders, and log, resume and note.
* [Architecture: read --image](architecture/read-image.md) - a captured screen as a PNG (2-3x fewer tokens for a look), and --squeeze.
* [Architecture: factory and inbox](architecture/factory-and-inbox.md) - Usenet claim board, structured Decision Inbox, TUI, Herdr mod, and AFK web view.
* [Architecture: channel bridge](architecture/channel-bridge.md) - modular `chan:<id>` queues, stdio/HTTP+SSE plugin contracts, Telegram/Teams Go binaries, and Bun/TS SDK.
* [Architecture: formal verification](architecture/formal-verification.md) - TLA+ specs (`everystate 0.4.14`), Spock Herdr sync model, standalone Lean 4.34.1 proofs, `everystate conform` tests, and fixed bugs.
* [Decision: Go](decisions/go-own-iterm2-client.md) - a single binary with our own iTerm2 client.
* [Decision: Python](decisions/python-for-iterm2.md) - superseded.
* [Decision: licence](decisions/mit-with-gpl-proto.md) - MIT, with the iTerm2 messages marked GPL-2.0-derived.
* [Playbook: add a backend](playbooks/add-a-backend.md) - the steps.
* [Playbook: cut a release](playbooks/cut-a-release.md) - tag, workflow, install check.
* [Playbook: AFK web inbox and Herdr setup](playbooks/afk-web-inbox.md) - Herdr Mobile, desktop mod, `ops.3cxo.work` tunnel, and dotfiles cutover.
