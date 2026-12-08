package main

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
)

// The overlay is a tray across the top of the screen. Below it, dimmed, is
// what the terminal showed (inside tmux) or the run's latest steps.

type keyHint struct{ key, label string }

func (u *ui) render() {
	if u.runID != "" && u.state == nil {
		return
	}
	width, height := u.scr.width, u.scr.height
	airy := height >= 16
	room := height - 4
	if airy {
		room -= 2
	}
	room = max(room, 1)

	title, detail := "Runbooks", ""
	var body []*line
	var keys []keyHint
	if u.runID == "" {
		body, keys = u.pickerBody(room, width)
	} else {
		title, detail = u.state.Recipe.Title, u.state.Recipe.Topic
		body, keys = u.runBody(room, width)
	}

	rows := []*line{headerRow(title, detail, width)}
	if airy {
		rows = append(rows, trayRow())
	}
	rows = append(rows, body...)
	if airy {
		rows = append(rows, trayRow())
	}
	rows = append(rows, keysRows(keys, width, u.handleKey)...)
	rows = append(rows, (&line{base: edgeBase}).add("", strings.Repeat("▀", width)))
	rows = append(rows, u.backdrop(height-len(rows), len(rows))...)

	u.rows = rows
	rendered := make([]string, len(rows))
	for i, row := range rows {
		rendered[i] = row.render(width)
	}
	u.scr.draw(rendered)
}

func trayRow() *line { return &line{base: trayBase} }

func headerRow(title, detail string, width int) *line {
	row := &line{base: highlightBase}
	row.add(styleBold, " ◆ trod")
	row.add("", "  ")
	row.add(styleBold, title)
	if detail != "" {
		gap := width - row.width() - runewidth.StringWidth(detail) - 1
		row.add("", strings.Repeat(" ", max(gap, 2))+detail)
	}
	return row
}

// keysRows lists the keys that work now, on two rows when one is too narrow.
// Clicking a key presses it.
func keysRows(keys []keyHint, width int, press func(key)) []*line {
	rows := []*line{trayRow().add("", " ")}
	for _, k := range keys {
		hint := runewidth.StringWidth(k.key+k.label) + 5
		if rows[len(rows)-1].width()+hint > width && len(rows) < 2 {
			rows = append(rows, trayRow().add("", " "))
		}
		row := rows[len(rows)-1]
		from := row.width()
		row.add(styleKey, " "+k.key+" ").add(colorMuted, " "+k.label+"  ")
		if name := hintKey(k.key); name != "" {
			row.onClick(from, row.width(), func() bool {
				press(key{name: name})
				return false
			})
		}
	}
	return rows
}

// hintKey names the key a hint shows, such as ctrl-x for ^X.
func hintKey(hint string) string {
	switch {
	case hint == "enter" || hint == "esc":
		return hint
	case strings.HasPrefix(hint, "^"):
		return "ctrl-" + strings.ToLower(hint[1:])
	}
	return ""
}

// hardWrap cuts text into pieces that fit width columns, for commands, which
// must show in full. It breaks after a space when it can.
func hardWrap(text string, width int) []string {
	width = max(width, 8)
	var parts []string
	for runewidth.StringWidth(text) > width {
		cut := runewidth.Truncate(text, width, "")
		if space := strings.LastIndexByte(cut, ' '); space > len(cut)/2 {
			cut = cut[:space+1]
		}
		parts = append(parts, cut)
		text = text[len(cut):]
	}
	return append(parts, text)
}

func textRow(style, indent, text string) *line {
	return trayRow().add(style, indent+text)
}

func wrappedRows(style, first, rest, text string, width int) []*line {
	var rows []*line
	for i, part := range wrapText(text, width-runewidth.StringWidth(first)-1) {
		indent := rest
		if i == 0 {
			indent = first
		}
		rows = append(rows, textRow(style, indent, part))
	}
	return rows
}

func wrapText(text string, width int) []string {
	var lines []string
	for _, paragraph := range strings.Split(text, "\n") {
		current := ""
		for _, word := range strings.Fields(paragraph) {
			switch {
			case current == "":
				current = word
			case runewidth.StringWidth(current+" "+word) > width:
				lines = append(lines, current)
				current = word
			default:
				current += " " + word
			}
		}
		lines = append(lines, current)
	}
	return lines
}

// backdrop fills the rows under the tray, starting at screen row first.
func (u *ui) backdrop(rows, first int) []*line {
	var texts []string
	if u.underneath != nil {
		if first < len(u.underneath) {
			texts = u.underneath[first:]
		}
	} else if u.state != nil {
		for _, h := range u.state.History {
			texts = append(texts, "  "+h.Mark+" "+firstLine(h.Text))
		}
		if len(texts) > rows-1 {
			texts = texts[len(texts)-rows+1:]
		}
		texts = append(make([]string, rows-len(texts)), texts...)
	}
	var lines []*line
	for i := 0; i < rows; i++ {
		row := &line{base: backdropBase}
		if i < len(texts) {
			row.add("", texts[i])
		}
		lines = append(lines, row)
	}
	return lines
}

func (u *ui) pickerBody(room, width int) ([]*line, []keyHint) {
	search := trayRow().add(colorMuted, "  Search  ").add(styleBold, string(u.query)).add(styleCaret, " ")
	if len(u.query) == 0 {
		search.add(colorMuted, " type to filter by topic, name or description")
	}
	rows := []*line{search, trayRow()}
	items := max(room-len(rows), 1)
	if u.message != "" {
		items = max(items-1, 1)
	}
	if len(u.items) == 0 {
		rows = append(rows, textRow(colorMuted, "  ", "No recipes found. Put .recipe files in "+strings.Join(recipeRoots(), ":")))
	}
	first := 0
	if u.cursor >= items {
		first = u.cursor - items + 1
	}
	for i := first; i < len(u.items) && i < first+items; i++ {
		row := itemRow(u.items[i], i == u.cursor)
		row.onClick(0, width, func() bool {
			u.cursor = i
			return true
		})
		rows = append(rows, row)
	}
	if u.message != "" {
		rows = append(rows, textRow(colorRed, "  ", u.message))
	}
	return rows, []keyHint{{"↑↓", "choose"}, {"enter", "open"}, {"^X", "stop a run"}, {"esc", "close"}}
}

func itemRow(item pickItem, selected bool) *line {
	row := trayRow()
	if selected {
		row.base = highlightBase
		row.add(colorAccent+styleBold, "  ▸ ")
	} else {
		row.add("", "    ")
	}
	switch {
	case item.problem != "":
		row.add(colorRed, "⚠ "+item.problem)
	case item.run != nil:
		r := item.run
		row.add(colorYellow, "↻ ")
		row.add(styleBold, r.Recipe.Title)
		row.add(colorYellow, "  "+runStatus(r))
		if r.Changed {
			row.add(colorMuted, " · recipe changed since it started")
		}
	default:
		r := item.recipe
		row.add(styleBold, r.Title)
		row.add(colorMuted, "  "+r.Topic)
		if r.About != "" {
			row.add(colorMuted, " · "+r.About)
		}
	}
	return row
}

func (u *ui) runBody(room, width int) ([]*line, []keyHint) {
	p := u.state.Pending
	if p != nil && p.Kind == kindQuestion && u.question != nil {
		return u.questionBody(p, room, width)
	}
	var main []*line
	var keys []keyHint
	stop := keyHint{"^X", "stop run"}
	back := keyHint{"esc", "back to shell"}
	switch {
	case p == nil || p.Kind == kindRefresh:
		main = append(main, textRow(colorMuted, "  ", "Working…"))
		keys = []keyHint{back, stop}
	case p.Kind == kindQuery || p.Kind == kindGet:
		main = append(main, textRow(colorMuted, "  ", "Working…"))
	case p.Kind == kindStep || p.Kind == kindTerminal:
		label := "NEXT STEP"
		if p.Kind == kindTerminal {
			label = "NEXT STEP · interactive, it gets the whole terminal"
		}
		main = append(main, textRow(colorAccent+styleBold, "  ", label))
		main = append(main, commandRows(p, width)...)
		keys = []keyHint{{"enter", "run"}, {"^S", "skip"}, back, stop}
	case p.Kind == kindFailed:
		main = append(main, textRow(colorRed+styleBold, "  ", fmt.Sprintf("✗ FAILED with status %d", p.Status)))
		main = append(main, commandRows(p, width)...)
		keys = []keyHint{{"enter", "run again"}, {"^S", "carry on"}, back, stop}
	case p.Kind == kindUnknown:
		main = append(main, textRow(colorYellow+styleBold, "  ", "? OUTCOME UNKNOWN"))
		main = append(main, wrappedRows(colorYellow, "  ", "  ", "The terminal closed while this step ran, so its outcome is unknown. Check what it already did before running it again.", width)...)
		main = append(main, commandRows(p, width)...)
		keys = []keyHint{{"enter", "run again"}, {"^S", "treat as done"}, back, stop}
	case p.Kind == kindFinished:
		if p.Error == "" {
			main = append(main, textRow(colorGreen+styleBold, "  ", "✓ Finished"))
		} else {
			main = append(main, textRow(colorRed+styleBold, "  ", "✗ The recipe stopped with an error:"))
			for _, text := range strings.Split(strings.TrimSpace(p.Error), "\n") {
				main = append(main, textRow(colorRed, "    ", text))
			}
		}
		keys = []keyHint{{"enter", "close"}}
	}
	if p != nil && p.Back {
		keys = append(keys, keyHint{"^B", "previous step"})
	}
	if u.message != "" {
		main = append(main, wrappedRows(colorRed, "  ", "  ", u.message, width)...)
	}
	notes := u.noteRows(width)
	if len(notes) > 0 {
		notes = append(notes, trayRow())
	}
	if len(main) > room {
		main = main[:room]
	}
	if len(main)+len(notes) > room {
		notes = nil
	}
	rows := u.historyRows(room - len(main) - len(notes))
	rows = append(rows, notes...)
	return append(rows, main...), keys
}

func (u *ui) noteRows(width int) []*line {
	var rows []*line
	for _, note := range u.state.Notes {
		rows = append(rows, wrappedRows(colorYellow, "  ℹ ", "    ", note, width)...)
	}
	return rows
}

// historyRows shows the last steps, followed by a blank row, in room rows.
func (u *ui) historyRows(room int) []*line {
	history := u.state.History
	if room < 2 || len(history) == 0 {
		return nil
	}
	if len(history) > min(room-1, historyShown) {
		history = history[len(history)-min(room-1, historyShown):]
	}
	var rows []*line
	for _, h := range history {
		color := colorGreen
		switch h.Mark {
		case "✗":
			color = colorRed
		case "?":
			color = colorYellow
		case "→", "▶":
			color = colorAccent
		case "↷":
			color = colorMuted
		}
		rows = append(rows, trayRow().add(color, "  "+h.Mark+" ").add(colorMuted, firstLine(h.Text)))
	}
	return append(rows, trayRow())
}

// commandRows shows a step's command in full, wrapping long lines.
func commandRows(p *request, width int) []*line {
	var rows []*line
	commands := strings.Split(p.Command, "\n")
	for i, text := range commands {
		if len(rows) >= 12 {
			rows = append(rows, textRow(colorMuted, "      ", fmt.Sprintf("… %d more lines", len(commands)-i)))
			break
		}
		for j, part := range hardWrap(printable(text), width-7) {
			mark := "      "
			if i == 0 && j == 0 {
				mark = "    $ "
			}
			rows = append(rows, trayRow().add(colorMuted, mark).add(styleBold, part))
		}
	}
	if len(p.Vars) > 0 {
		rows = append(rows, wrappedRows(colorMuted, "      with ", "           ", describeVars(p.Vars), width)...)
	}
	return rows
}

// offsetAt returns where in text the character drawn at column starts.
func offsetAt(text string, column int) int {
	used := 0
	for i, r := range text {
		used += runewidth.RuneWidth(r)
		if used > column {
			return i
		}
	}
	return len(text)
}

func (u *ui) questionBody(p *request, room, width int) ([]*line, []keyHint) {
	q := u.question
	top := u.noteRows(width)
	top = append(top, wrappedRows(styleBold, "  ? ", "    ", p.Question, width)...)
	if d := describeExpect(p.Expect); d != "" {
		top = append(top, textRow(colorMuted, "    ", "expects "+d))
	}
	if p.Source != "" {
		top = append(top, textRow(colorMuted, "    ", "from  "+firstLine(p.Source)))
	}

	var bottom []*line
	answer := trayRow().add(colorAccent+styleBold, "  Answer  ")
	switch {
	case q.typing:
		caret := len(string(q.typed[:q.caret]))
		text := string(q.typed)
		answer.add(styleBold, text[:caret])
		if q.caret < len(q.typed) {
			answer.add(styleCaret, string(q.typed[q.caret]))
			answer.add(styleBold, string(q.typed[q.caret+1:]))
		} else {
			answer.add(styleCaret, " ")
		}
	case q.sel >= 0:
		answer.add(stylePicked, q.selection())
	default:
		answer.add(colorMuted, "type an answer")
	}
	bottom = append(bottom, trayRow())
	if row := jevRow(p.Suggestion, q.lines); row != nil {
		bottom = append(bottom, row, trayRow())
	}
	bottom = append(bottom, answer)
	problem := q.err
	if problem == "" {
		problem = p.Problem
	}
	if problem != "" {
		bottom = append(bottom, textRow(colorRed, "  ", problem))
	}
	if u.message != "" {
		bottom = append(bottom, textRow(colorRed, "  ", u.message))
	}

	keys := []keyHint{{"←→↑↓", "pick"}, {"shift →", "widen"}, {"enter", "accept"}}
	if q.typing {
		keys = []keyHint{{"enter", "accept"}}
		if q.sel >= 0 {
			keys = append(keys, keyHint{"↑↓", "pick from the output"})
		}
	}
	if p.Refreshable {
		keys = append(keys, keyHint{"^R", "refresh"})
	}
	keys = append(keys, keyHint{"esc", "back to shell"})
	if p.Back {
		keys = append(keys, keyHint{"^B", "previous step"})
	}

	if keep := room - len(bottom) - 1; len(top) > keep {
		top = top[len(top)-max(keep, 1):]
	}
	space := max(room-len(top)-len(bottom), 1)
	var output []*line
	if len(q.lines) == 0 {
		if p.Source != "" {
			output = append(output, textRow(colorMuted, "  │ ", "(no output)"))
		}
	} else {
		if q.sel >= 0 {
			if selLine := q.cands[q.sel].line; selLine < q.first || selLine >= q.first+space {
				q.first = selLine - space/2
			}
		}
		q.first = max(min(q.first, len(q.lines)-space), 0)
		first := q.first
		for i := first; i < len(q.lines) && i < first+space; i++ {
			output = append(output, q.outputRow(i, width))
		}
	}
	return append(append(top, output...), bottom...), keys
}

// jevRow tells what Jev suggests and how far to trust it.
func jevRow(s *suggestion, lines []string) *line {
	if s == nil {
		return nil
	}
	row := trayRow()
	if s.Error != "" {
		return row.add(colorMuted, "  ✦ Jev could not answer: "+s.Error)
	}
	if s.Line >= len(lines) || s.End > len(lines[s.Line]) {
		return nil
	}
	value := lines[s.Line][s.Start:s.End]
	sure := fmt.Sprintf("  %.0f%% sure", 100*s.Confidence)
	switch {
	case s.Plausible < plausibleEnough:
		return row.add(colorYellow+styleBold, "  ✦ Jev finds no clear answer here, best guess ").add(styleBold, value)
	case s.Confidence < sureEnough:
		return row.add(colorYellow+styleBold, "  ✦ Jev's best guess ").add(styleBold, value).add(colorYellow, sure+", check it")
	}
	return row.add(colorAccent+styleBold, "  ✦ Jev suggests ").add(styleBold, value).add(colorAccent, sure)
}

// outputRow shows line i of the output, with the picked value highlighted.
// Clicking a value picks it.
func (q *questionState) outputRow(i, width int) *line {
	text := q.lines[i]
	row := trayRow().add(colorMuted, "  │ ")
	hidden, ellipsis := 0, 0
	if q.typing || q.sel < 0 || q.cands[q.sel].line != i {
		row.add("", text)
	} else {
		c := q.cands[q.sel]
		before, picked, after := text[:c.start], text[c.start:q.end], text[q.end:]
		if shift := runewidth.StringWidth(before+picked) - (width - 6); shift > 0 {
			for hidden < len(before) && runewidth.StringWidth(before[:hidden]) < shift+1 {
				_, size := utf8.DecodeRuneInString(before[hidden:])
				hidden += size
			}
			before, ellipsis = "…"+before[hidden:], 1
		}
		row.add("", before).add(stylePicked, picked).add("", after)
	}
	column := func(offset int) int { return 4 + ellipsis + runewidth.StringWidth(text[hidden:offset]) }
	offset := func(column int) int { return hidden + offsetAt(text[hidden:], column-4-ellipsis) }
	row.drag = func(from, to int) {
		start, end := offset(min(from, to)), offset(max(from, to))
		if end < len(text) {
			_, size := utf8.DecodeRuneInString(text[end:])
			end += size
		}
		q.pickSpan(i, start, end)
	}
	for n, c := range q.cands {
		if c.line == i && c.start >= hidden {
			row.onClick(column(c.start), column(c.end), func() bool {
				q.choose(n)
				q.stopTyping()
				return true
			})
		}
	}
	return row
}
