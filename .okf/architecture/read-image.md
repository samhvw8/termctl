---
type: Architecture
title: read --image and --squeeze
description: harness-ops read renders the captured screen text as a grayscale PNG (2-3x fewer tokens than the text for a look), or squeezes long runs in the text; the text stays the only exact source.
tags: [architecture, harness, read, tokens]
generated: { by: claude-code/opus-5.5, at: '2026-11-28T17:00:00Z' }
---

# Why

An agent that reads a pane to see "what is going on" pays for every character of the screen as text tokens. An image of the same screen costs about `width * height / 750` tokens, whatever it shows. Measured 2026-11-28 by the lead (claude -p, Haiku token counts; Sonnet read the PNG back):

| Screen | Text tokens | PNG at 10 px, tokens | Sonnet read-back of the PNG |
|---|---|---|---|
| Claude Code TUI, 145 cols x 50 | 2110 | 712 | 94% of characters; misses only icons and bar lengths |
| Claude Code TUI, 255 cols | 2235 | 1283 | 85% |
| agy, about 300 cols | 2563 | about 1500 | 83% at 10 px; 8 px unreadable (the API scales a side over 1568 px down) |

So an image is 2-3x cheaper for a look, and the text stays the only exact source: read dialogs and commands as text.

# How

`harness-ops read TARGET --image [--px N] [-n LINES]` captures the same lines as `read` (`Backend.Capture`), so it works on every backend: it draws text, it takes no window screenshot. Code: `internal/look` (`Plan`, `Render`, `Squeeze`), `lookCmd` in `internal/cli/harness.go`, `Ops.WriteScreenImage` and `Journal.WriteData`.

- **Font:** Go Mono (`golang.org/x/image/font/gofont/gomono`), embedded, black on white, 8-bit grayscale PNG. One cell is 6 x 12 px at 10 px. `--px` defaults to 10 and is refused below 10 (exit 2).
- **Missing glyphs:** Go Mono has the square box-drawing lines and blocks, Latin-1 and Latin Extended-A, but no rounded corners, no `✓ ✗ ❯ ⏺ ⎿ ✻`, no combining marks, no CJK, and none of the Vietnamese letters with a horn, a hook above or a dot below. A rune it lacks is drawn as the nearest glyph it has (`╭` as `┌`, `❯` as `>`, `⏺` as `●`), or, for a letter, as the same letter with the most of its marks the font has (`ộ` as `ô`, `ơ` as `o`, through `golang.org/x/text/unicode/norm`); anything else is a hollow box. Rendering never fails on text.
- **Width:** a rune takes 1 cell, 2 for East Asian wide and emoji ranges, 0 for a combining mark (a small table, not the full Unicode width rules).
- **Size rule:** trailing spaces and blank trailing lines are dropped. When a side would pass 1568 px, the left columns and the bottom lines are kept (a terminal does not wrap, and the newest output is at the bottom), and a marker line on top says what was cut: `[40 columns cut on the right, 71 lines cut above]`. At 10 px that is 260 columns and 129 lines plus the marker.
- **File:** `<state>/projects/<project>/<unix>-screen-<pane>.png` (the pane address cut to 8 characters, `:` as `_`), the same folder and never-overwrite rule as long messages ([the journal](/architecture/journal.md)); the command prints only the path.

`harness-ops read TARGET --squeeze` prints the text with each run of 4 or more of one non-space character written as `c×N` (a rule line becomes `─×80`). It is lossy, for a look only: never parse a squeezed screen. `--squeeze` with `--image` is refused.

# Measured

A real render on 2026-11-28 (this session's own Claude Code pane on iTerm2, 145 cols x 50 lines): an 878 x 608 PNG of 40.7 KB. Counted with `claude -p --model haiku` reading each file, against a run that read a 3-byte file: the PNG cost about 760 tokens (`878 * 608 / 750` = 712, plus framing), the text about 2550, the squeezed text about 2320 (9% less; this screen had few rule lines). So the image was about 3.4x cheaper than the text.

Tests: `TestCellAt10PxIs6By12`, `TestPlanSizeMath`, `TestRenderDrawsTextWhereItIs`, `TestGlyphFallbacks`, `TestSqueeze` (`internal/look`), `TestReadImageAndSqueeze` (CLI on the fake backend).
