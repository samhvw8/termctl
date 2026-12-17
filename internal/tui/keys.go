package tui

import "unicode/utf8"

// KeyKind classifies decoded terminal input events.
type KeyKind int

const (
	KeyRune KeyKind = iota
	KeyEnter
	KeyEsc
	KeyBackspace
	KeyTab
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyCtrlC
)

// KeyEvent is one user keystroke.
type KeyEvent struct {
	Kind KeyKind
	Rune rune
}

// ParseKeys decodes a raw ANSI/UTF-8 read buffer into KeyEvents.
func ParseKeys(buf []byte) []KeyEvent {
	var out []KeyEvent
	for i := 0; i < len(buf); {
		b := buf[i]
		switch b {
		case 0x03:
			out = append(out, KeyEvent{Kind: KeyCtrlC})
			i++
		case '\r', '\n':
			out = append(out, KeyEvent{Kind: KeyEnter})
			i++
		case '\t':
			out = append(out, KeyEvent{Kind: KeyTab})
			i++
		case 0x7f, 0x08:
			out = append(out, KeyEvent{Kind: KeyBackspace})
			i++
		case 0x1b:
			if i+2 < len(buf) && (buf[i+1] == '[' || buf[i+1] == 'O') {
				switch buf[i+2] {
				case 'A':
					out = append(out, KeyEvent{Kind: KeyUp})
					i += 3
					continue
				case 'B':
					out = append(out, KeyEvent{Kind: KeyDown})
					i += 3
					continue
				case 'C':
					out = append(out, KeyEvent{Kind: KeyRight})
					i += 3
					continue
				case 'D':
					out = append(out, KeyEvent{Kind: KeyLeft})
					i += 3
					continue
				}
			}
			out = append(out, KeyEvent{Kind: KeyEsc})
			i++
		default:
			if b < 0x20 {
				i++
				continue
			}
			r, sz := utf8.DecodeRune(buf[i:])
			if r == utf8.RuneError && sz == 1 {
				i++
				continue
			}
			out = append(out, KeyEvent{Kind: KeyRune, Rune: r})
			i += sz
		}
	}
	return out
}
