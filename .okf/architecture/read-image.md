---
type: Architecture
title: read --image and --squeeze
description: harness-ops read renders the captured screen as a PNG (color on tmux, iTerm2 and Rex; grayscale on hc or with --gray; 2-3x fewer tokens than the text for a look), or squeezes long runs in the text; the text stays the only exact source.
tags: [architecture, harness, read, tokens]
generated: { by: claude-code/opus-5.5, at: '2026-11-29T00:20:00Z' }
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

`harness-ops read TARGET --image [--gray] [--px N] [-n LINES]` captures the same lines as `read`, so it works on every backend: it draws text, it takes no window screenshot. Code: `internal/term/styled.go` (`StyledCapturer`, `ParseANSI`, `TrimStyledScreen`), `internal/look` (`Plan`, `Render`, `PlanStyled`, `RenderStyled`, `Squeeze`), `lookCmd` in `internal/cli/harness.go`, `Ops.WriteScreenImage` and `ScreenDir` in `internal/harness/screens.go`.

- **Color vs grayscale:** backends that implement `term.StyledCapturer` render in color by default (`tmux` via `capture-pane -p -e`, `Rex` via `block call format {"format":"vt","trim":true}`, both parsed by the shared ANSI SGR parser, which skips the arguments of SGR 58 (underline color, not drawn) and 59, and ignores a CSI ending in `m` that has a private prefix (`< = > ?`, as in xterm's `ESC[>4;2m`) or intermediate bytes; `iTerm2` via `GetBufferRequest` with `include_styles=true` and `LineContents.style` `CellStyle`; the repeats of `CellStyle` and `code_points_per_cell` are clamped to the pane's width, or 4096 cells when it is not known, so a malformed reply cannot allocate without bound). `hc` (0.1.22) returns plain text only and renders in grayscale, as does any backend when `--gray` is passed.
- **iTerm2 alternate colors** (council review O5, 2026-11-29): iTerm2's `CellStyle` gives `fgAlternate`/`bgAlternate` `DEFAULT` or `REVERSED_DEFAULT`. `DEFAULT` is the role's own default color. `REVERSED_DEFAULT` as foreground is the default background color, and as background the default foreground color: `term.ColorDefaultSwapped`, which `look` resolves to the other role's default. It is not an inverse: an explicit background on the same cell stays.
- **Font and palette:** Go Mono (`golang.org/x/image/font/gofont/gomono`) and Go Mono Bold (`gomonobold`), embedded, dark text on a white background by default. One cell is 6 x 12 px at 10 px. `--px` defaults to 10 and is refused below 10 or above 200 (`look.MinPx`, `look.MaxPx`; exit 2). Every flag is checked before the backend opens, so a bad one is always a usage error. A cell too large for one row of 1568 px makes `Plan` return an error, never panic (before, `--px 2000` panicked). Styled renders use a standard xterm 256-color palette (plus 24-bit RGB), swap fg/bg on inverse, fall back to black or white when resolved fg/bg WCAG contrast is below 3:1 (keeping default fg readable on dark panels), and blend fg toward bg on faint. Grayscale renders are 8-bit grayscale PNGs.
- **Missing glyphs:** Go Mono has the square box-drawing lines and blocks, Latin-1 and Latin Extended-A, but no rounded corners, no `✓ ✗ ❯ ⏺ ⎿ ✻`, no combining marks, no CJK, and none of the Vietnamese letters with a horn, a hook above or a dot below. A rune it lacks is drawn as the nearest glyph it has (`╭` as `┌`, `❯` as `>`, `⏺` as `●`), or, for a letter, as the same letter with the most of its marks the font has (`ộ` as `ô`, `ơ` as `o`, through `golang.org/x/text/unicode/norm`); anything else is a hollow box. Rendering never fails on text.
- **Width:** `term.RuneWidth`, the one width rule of termctl (the iTerm2 cell styles use it too): 0 for a combining mark, a zero-width joiner or a variation selector, 2 for an East Asian Wide or Fullwidth rune (`golang.org/x/text/width`), else 1. Since Unicode 9 every emoji with emoji presentation is Wide there (`✅ ❌ ⭐ ⚡ ⏳ ✨ 🚀`), so no emoji table is kept; text-presentation and Ambiguous symbols (`❤ ✓ ⏺ ─ ●`) take 1. Until 2026-11-29 a small range table gave `✅ ❌ ⭐ 🚀` width 1, and every cell after them shifted.
- **Size rule:** trailing spaces and blank trailing lines are dropped. When a side would pass 1568 px, the left columns and the bottom lines are kept (a terminal does not wrap, and the newest output is at the bottom), and a marker line on top says what was cut: `[40 columns cut on the right, 71 lines cut above]`. At 10 px that is 260 columns and 129 lines plus the marker. `-n` is capped at the lines that fit one image (`look.MaxRows`: 130 at 10 px) before the capture, so `-n 100000` never reads and parses a whole scrollback for lines the size rule would cut.
- **File:** `<screens>/<unix>-screen-<pane>.png` (the pane address cut to 8 characters, `:` as `_`; never overwritten, a second render in the same second gets `-2`), mode 0600 in a 0700 folder, since a screen can show secrets; the command prints only the path. `<screens>` is a cache, not the state folder: `TERMCTL_SCREEN_DIR`, else `<TERMCTL_STATE_DIR>/screens` when that is set (a test or an experiment keeps its screens in its own throwaway folder), else `$XDG_CACHE_HOME/termctl/screens`, else `~/.cache/termctl/screens`. A folder that is not absolute (no home folder, a relative variable) is an error, never the current folder. Each write keeps only the newest 50 screens there (`ScreenKeep`, by modification time) and removes nothing that is not a screen file. Until 2026-11-29 screens went to the live state folder (`projects/<project>/`), mode 0644, and were never removed.

`harness-ops read TARGET --squeeze` prints the text with each run of 4 or more of one non-space character written as `c×N` (a rule line becomes `─×80`). It is lossy, for a look only: never parse a squeezed screen. `--squeeze` with `--image` is refused.

# Measured

A real render on 2026-11-28 (this session's own Claude Code pane on iTerm2, 145 cols x 50 lines): an 878 x 608 PNG of 40.7 KB. Counted with `claude -p --model haiku` reading each file, against a run that read a 3-byte file: the PNG cost about 760 tokens (`878 * 608 / 750` = 712, plus framing), the text about 2550, the squeezed text about 2320 (9% less; this screen had few rule lines). So the image was about 3.4x cheaper than the text.

A color vs grayscale check on 2026-11-29 (30-line colored screen on a private tmux pane, 10 px) with `claude -p --model haiku`: the color PNG (332 x 368 px, 17 KB, `width*height/750` = 163) cost 502 `cache_creation_input_tokens` (including 112 turn-1 thinking tokens -> 390 non-thinking tokens), and the same screen with `--gray` (326 x 368 px, 6.7 KB, `width*height/750` = 160) cost 533 `cache_creation_input_tokens` (141 thinking tokens -> 392 non-thinking tokens): color adds no extra token cost.

Tests: `TestParseANSISGR`, `TestParseANSIMalformedNeverPanics`, `TestTrimStyledScreenMatchesTrimScreen`, `TestRuneWidth`, `TestITerm2CaptureStyledMapsCellStyle`, `TestITerm2AlternateColors` (`internal/term`), `TestDefaultSwappedColors`, `TestCellAt10PxIs6By12`, `TestPlanSizeMath`, `TestRenderDrawsTextWhereItIs`, `TestRenderStyledColorsAndAttributes`, `TestHugeCellsAreAnErrorNotAPanic`, `TestEmojiTakeTwoCells`, `TestGlyphFallbacks`, `TestSqueeze` (`internal/look`), `TestReadImageAndSqueeze`, `TestReadImageBounds` (`internal/cli`), `TestScreenImagesAreAPrivatePrunedCache`, `TestScreenDirIsAbsoluteOrAnError` (`internal/harness`), `TestReadImageColorOnTmux` and `TestRexReadImageColor` (`e2e`).
