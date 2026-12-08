package main

import (
	"bytes"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
	"golang.org/x/term"
)

// screen draws the overlay on the terminal's alternate screen, the way full
// screen programs such as less do. Leaving it brings back the shell's screen,
// cursor and half-typed line exactly as they were.
type screen struct {
	tty    *os.File
	saved  *term.State
	width  int
	height int
}

// openScreen enters the alternate screen unless an earlier overlay left it
// on for a quiet step, which spares a flicker.
func openScreen(alreadyAlternate, mouse bool) (*screen, error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	saved, err := term.MakeRaw(int(tty.Fd()))
	if err != nil {
		tty.Close()
		return nil, err
	}
	s := &screen{tty: tty, saved: saved}
	s.measure()
	if !alreadyAlternate {
		tty.WriteString("\x1b[?1049h")
	}
	tty.WriteString("\x1b[?25l\x1b[?2004h")
	if mouse {
		tty.WriteString("\x1b[?1002h\x1b[?1006h")
	}
	return s, nil
}

func (s *screen) measure() {
	s.width, s.height = 80, 24
	if w, h, err := term.GetSize(int(s.tty.Fd())); err == nil && w > 0 && h > 0 {
		s.width, s.height = w, h
	}
}

func (s *screen) draw(rows []string) {
	if len(rows) > s.height {
		rows = rows[:s.height]
	}
	var b strings.Builder
	b.WriteString("\x1b[?2026h\x1b[H")
	for i, row := range rows {
		b.WriteString(row)
		if i < len(rows)-1 {
			b.WriteString("\r\n")
		}
	}
	b.WriteString("\x1b[0m\x1b[J\x1b[?2026l")
	s.tty.WriteString(b.String())
}

// close hands the terminal back. With leave, the shell's screen comes back;
// without it the overlay stays up while the shell runs a quiet step. paste
// says whether the shell expects bracketed paste to stay on.
func (s *screen) close(leave, paste bool) {
	s.tty.WriteString("\x1b[?1002l\x1b[?1006l")
	if !paste {
		s.tty.WriteString("\x1b[?2004l")
	}
	s.tty.WriteString("\x1b[?25h")
	if leave {
		s.tty.WriteString("\x1b[?1049l")
	}
	term.Restore(int(s.tty.Fd()), s.saved)
	s.tty.Close()
}

// A key is a key press, a paste, or a click or drag of the mouse to column
// x and row y, counted from 0.
type key struct {
	name string
	text string
	x, y int
}

// readKeys decodes terminal input into keys. A lone Esc is told apart from
// the start of an escape sequence by a short pause.
func (s *screen) readKeys() <-chan key {
	chunks := make(chan []byte)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := s.tty.Read(buf)
			if err != nil {
				close(chunks)
				return
			}
			chunks <- append([]byte(nil), buf[:n]...)
		}
	}()
	keys := make(chan key, 64)
	go func() {
		defer close(keys)
		var pending []byte
		for {
			var timeout <-chan time.Time
			switch {
			case bytes.HasPrefix(pending, []byte("\x1b[200~")):
				timeout = time.After(time.Second)
			case len(pending) > 0:
				timeout = time.After(40 * time.Millisecond)
			}
			select {
			case chunk, ok := <-chunks:
				if !ok {
					return
				}
				pending = append(pending, chunk...)
			case <-timeout:
				for len(pending) > 0 {
					k, n := decodeKey(pending, true)
					keys <- k
					pending = pending[n:]
				}
				continue
			}
			for len(pending) > 0 {
				k, n := decodeKey(pending, false)
				if n == 0 {
					break
				}
				if k.name != "" {
					keys <- k
				}
				pending = pending[n:]
			}
		}
	}()
	return keys
}

var escapeKeys = map[string]string{
	"[A": "up", "[B": "down", "[C": "right", "[D": "left",
	"OA": "up", "OB": "down", "OC": "right", "OD": "left",
	"[H": "home", "[F": "end", "OH": "home", "OF": "end",
	"[1~": "home", "[4~": "end", "[7~": "home", "[8~": "end",
	"[3~": "delete", "[5~": "pgup", "[6~": "pgdn",
	"[1;2C": "shift-right", "[1;2D": "shift-left",
	"[1;5C": "right", "[1;5D": "left", "[Z": "shift-tab",
}

// decodeKey returns the key at the start of b and how many bytes it used.
// It returns 0 bytes when b holds only the start of a sequence, unless final
// is set, in which case whatever is there is taken as typed.
func decodeKey(b []byte, final bool) (key, int) {
	switch c := b[0]; {
	case c == 0x1b:
		if len(b) == 1 {
			if final {
				return key{name: "esc"}, 1
			}
			return key{}, 0
		}
		if b[1] != '[' && b[1] != 'O' {
			return key{name: "alt"}, 2
		}
		end := 2
		for end < len(b) && (b[end] < 0x40 || b[end] > 0x7e) {
			end++
		}
		if end >= len(b) {
			if final {
				return key{name: "esc"}, 1
			}
			return key{}, 0
		}
		seq := string(b[1 : end+1])
		if seq == "[200~" {
			rest := string(b[end+1:])
			stop := strings.Index(rest, "\x1b[201~")
			if stop < 0 {
				if final {
					return key{name: "paste", text: unifyNewlines(rest)}, len(b)
				}
				return key{}, 0
			}
			return key{name: "paste", text: unifyNewlines(rest[:stop])}, end + 1 + stop + 6
		}
		if strings.HasPrefix(seq, "[<") {
			return decodeMouse(seq), end + 1
		}
		return key{name: escapeKeys[seq]}, end + 1
	case c == '\r' || c == '\n':
		return key{name: "enter"}, 1
	case c == 0x7f || c == 0x08:
		return key{name: "backspace"}, 1
	case c == '\t':
		return key{name: "tab"}, 1
	case c < 0x20:
		return key{name: "ctrl-" + string(rune('a'+c-1))}, 1
	}
	if !utf8.FullRune(b) && !final {
		return key{}, 0
	}
	r, n := utf8.DecodeRune(b)
	if r == utf8.RuneError {
		return key{}, n
	}
	return key{name: "rune", text: string(r)}, n
}

// decodeMouse reads a mouse report such as [<0;12;5M. Only the left button
// counts: pressing it is a click, and moving while it is held is a drag.
func decodeMouse(seq string) key {
	var button, x, y int
	var kind rune
	if _, err := fmt.Sscanf(seq, "[<%d;%d;%d%c", &button, &x, &y, &kind); err != nil || kind != 'M' {
		return key{}
	}
	switch button {
	case 0:
		return key{name: "click", x: x - 1, y: y - 1}
	case 32:
		return key{name: "drag", x: x - 1, y: y - 1}
	}
	return key{}
}

// unifyNewlines turns the carriage returns terminals send for pasted line
// breaks into newlines.
func unifyNewlines(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}

func watchResize() <-chan os.Signal {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGWINCH)
	return ch
}

// Colours. The tray keeps its own dark background so it reads the same on
// light and dark terminals.
const (
	styleReset    = "\x1b[0m"
	styleBold     = "\x1b[1m"
	styleDim      = "\x1b[2m"
	styleCyan     = "\x1b[36m"
	trayBase      = "\x1b[0;38;5;254;48;5;237m"
	highlightBase = "\x1b[0;38;5;231;48;5;24m"
	backdropBase  = "\x1b[0;38;5;242m"
	edgeBase      = "\x1b[0;38;5;237m"
	colorAccent   = "\x1b[38;5;117m"
	colorGreen    = "\x1b[38;5;114m"
	colorRed      = "\x1b[38;5;210m"
	colorYellow   = "\x1b[38;5;222m"
	colorMuted    = "\x1b[38;5;247m"
	styleKey      = "\x1b[1;38;5;237;48;5;252m"
	stylePicked   = "\x1b[1;38;5;16;48;5;117m"
	styleCaret    = "\x1b[7m"
)

// line builds one row of the screen from styled pieces. base is the row's
// own colours, which every piece is drawn on.
type line struct {
	base   string
	pieces []piece
	clicks []clickable
	drag   func(from, to int)
}

type piece struct{ style, text string }

// A clickable is a range of columns of a row. click returns whether it
// picked something, which a double click then confirms.
type clickable struct {
	from, to int
	click    func() bool
}

func (l *line) onClick(from, to int, click func() bool) {
	l.clicks = append(l.clicks, clickable{from, to, click})
}

func (l *line) add(style, text string) *line {
	l.pieces = append(l.pieces, piece{style, text})
	return l
}

func (l *line) width() int {
	w := 0
	for _, p := range l.pieces {
		w += runewidth.StringWidth(printable(p.text))
	}
	return w
}

// render draws the row cut or padded to exactly width columns.
func (l *line) render(width int) string {
	var b strings.Builder
	b.WriteString(l.base)
	used := 0
	for _, p := range l.pieces {
		if used >= width {
			break
		}
		text := printable(p.text)
		w := runewidth.StringWidth(text)
		if used+w > width {
			text = runewidth.Truncate(text, width-used, "…")
			w = runewidth.StringWidth(text)
		}
		b.WriteString(p.style)
		b.WriteString(text)
		b.WriteString(styleReset)
		b.WriteString(l.base)
		used += w
	}
	if used < width {
		b.WriteString(strings.Repeat(" ", width-used))
	}
	b.WriteString(styleReset)
	return b.String()
}

// printable makes text safe for one row of the tray.
func printable(text string) string {
	if strings.IndexFunc(text, func(r rune) bool { return r < 0x20 || r == 0x7f }) < 0 {
		return text
	}
	var b strings.Builder
	for _, r := range text {
		switch {
		case r == '\t':
			b.WriteString("    ")
		case r < 0x20 || r == 0x7f:
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// cleanOutput makes captured output safe to draw: no escape sequences or
// control characters, and tabs expanded.
func cleanOutput(output string) []string {
	output = strings.TrimRight(output, "\n")
	if output == "" {
		return nil
	}
	var lines []string
	for _, raw := range strings.Split(output, "\n") {
		raw = stripEscapes(strings.TrimSuffix(raw, "\r"))
		var b strings.Builder
		col := 0
		for _, r := range raw {
			switch {
			case r == '\t':
				pad := 8 - col%8
				b.WriteString(strings.Repeat(" ", pad))
				col += pad
			case r < 0x20 || r == 0x7f:
			default:
				b.WriteRune(r)
				col += runewidth.RuneWidth(r)
			}
		}
		lines = append(lines, b.String())
	}
	return lines
}

// stripEscapes removes terminal control sequences: CSI, string sequences
// such as OSC that end with BEL or ESC \, and two-or-more byte escapes such
// as ESC ( B.
func stripEscapes(s string) string {
	if !strings.Contains(s, "\x1b") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != 0x1b {
			b.WriteByte(s[i])
			continue
		}
		i++
		if i >= len(s) {
			break
		}
		switch s[i] {
		case '[':
			for i++; i < len(s) && (s[i] < 0x40 || s[i] > 0x7e); i++ {
			}
		case ']', 'P', '_', '^', 'X':
			for i++; i < len(s); i++ {
				if s[i] == 0x07 {
					break
				}
				if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
					i++
					break
				}
			}
		default:
			for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
				i++
			}
		}
	}
	return b.String()
}
