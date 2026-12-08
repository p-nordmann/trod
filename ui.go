package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// Exit codes of "trod ui", read by the shell adapters.
const (
	exitRunStep   = 0 // the step file holds a visible step for the shell
	exitToShell   = 1
	exitProblem   = 2
	exitQuietStep = 3 // the step file holds a quiet step; the overlay stays up
	maxCaptured   = 4 << 20
	historyShown  = 4
)

type uiOptions struct {
	shell   string
	pid     int
	channel string
	status  *int
	query   string
	paste   bool
	adapter int
}

// channelState remembers, between two runs of the overlay, which request the
// shell was asked to carry out.
type channelState struct {
	Run     string `json:"run"`
	Seq     int    `json:"seq"`
	Kind    string `json:"kind"`
	Capture bool   `json:"capture"`
}

type pickItem struct {
	run     *runView
	recipe  *recipeInfo
	problem string
}

type ui struct {
	opts   uiOptions
	client *daemonClient
	scr    *screen

	query   []rune
	listing *listing
	items   []pickItem
	cursor  int
	message string

	runID       string
	state       *runView
	question    *questionState
	rows        []*line
	lastClick   key
	lastClickAt time.Time
	picked      bool
	confirmStop bool
	underneath  []string

	done  bool
	exit  int
	quiet bool
}

func runUI(opts uiOptions) int {
	signal.Ignore(syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTSTP)
	if opts.adapter != adapterVersion {
		fmt.Fprintln(os.Stderr, "trod was updated; open a new terminal, or run: exec $SHELL")
		return exitProblem
	}
	client, err := dialDaemon()
	if err != nil {
		fmt.Fprintln(os.Stderr, "trod:", err)
		return exitProblem
	}
	defer client.close()
	runID := deliverResult(client, opts)
	altMarker := filepath.Join(opts.channel, "alternate")
	alreadyAlternate := os.Remove(altMarker) == nil
	underneath := loadScreenUnderneath(opts.channel, alreadyAlternate)
	cfg, configErr := loadConfig()
	scr, err := openScreen(alreadyAlternate, cfg.Mouse)
	if err != nil {
		fmt.Fprintln(os.Stderr, "trod: no terminal:", err)
		return exitProblem
	}
	os.WriteFile(altMarker, nil, 0o600)
	u := &ui{opts: opts, client: client, scr: scr, query: []rune(opts.query), underneath: underneath}
	if runID != "" {
		if err := u.attach(runID); err != nil {
			u.openPicker(err.Error())
		}
	} else if configErr != nil {
		u.openPicker(configErr.Error())
	} else {
		u.openPicker("")
	}
	u.loop()
	if !u.quiet {
		os.Remove(altMarker)
	}
	scr.close(!u.quiet, opts.paste && u.exit == exitToShell)
	return u.exit
}

// loadScreenUnderneath returns the text the overlay covers, when the
// terminal can tell: only tmux can. It is kept for the overlays of later
// quiet steps, which start with the overlay already up.
func loadScreenUnderneath(channel string, alreadyAlternate bool) []string {
	saved := filepath.Join(channel, "underneath")
	if alreadyAlternate {
		data, err := os.ReadFile(saved)
		if err != nil {
			return nil
		}
		return strings.Split(string(data), "\n")
	}
	os.Remove(saved)
	pane := os.Getenv("TMUX_PANE")
	if os.Getenv("TMUX") == "" || pane == "" {
		return nil
	}
	out, err := exec.Command("tmux", "capture-pane", "-p", "-t", pane).Output()
	if err != nil {
		return nil
	}
	os.WriteFile(saved, out, 0o600)
	return strings.Split(string(out), "\n")
}

// deliverResult reports what the shell did for the previous overlay, and
// returns the run to go back to.
func deliverResult(client *daemonClient, opts uiOptions) string {
	if opts.channel == "" {
		return ""
	}
	path := filepath.Join(opts.channel, "state.json")
	var st channelState
	if readJSON(path, &st) != nil {
		return ""
	}
	os.Remove(path)
	rep := reply{Unknown: opts.status == nil}
	if opts.status != nil {
		rep.Status = *opts.status
		out, errFile, valueFile := channelFiles(opts.channel, st.Seq)
		switch st.Kind {
		case kindStep, kindRefresh:
			if st.Capture {
				waitForFile(out+".done", time.Second)
				rep.Stdout = readCapped(out)
			}
		case kindQuery:
			rep.Stdout = readCapped(out)
			rep.Stderr = readCapped(errFile)
		case kindGet:
			value, err := os.ReadFile(valueFile)
			rep.Value, rep.Unset = string(value), err != nil
		}
		for _, path := range []string{out, out + ".done", errFile, valueFile} {
			os.Remove(path)
		}
	}
	client.call(message{Op: "result", Run: st.Run, Seq: st.Seq, PID: opts.pid, Reply: &rep})
	return st.Run
}

// channelFiles names where one request's output goes. Each request has its
// own names, so a background job still holding an older step's output open
// cannot spill into this one.
func channelFiles(channel string, seq int) (out, errFile, value string) {
	suffix := fmt.Sprintf("-%d", seq)
	return filepath.Join(channel, "out"+suffix), filepath.Join(channel, "err"+suffix), filepath.Join(channel, "value"+suffix)
}

// waitForFile gives tee a moment to finish after the step returned. It only
// takes longer when a background job keeps the step's output open.
func waitForFile(path string, limit time.Duration) {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func readCapped(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	data, _ := io.ReadAll(io.LimitReader(f, maxCaptured))
	return string(data)
}

func (u *ui) loop() {
	keys := u.scr.readKeys()
	resize := watchResize()
	u.render()
	for !u.done {
		select {
		case k, ok := <-keys:
			if !ok {
				u.returnToShell()
				return
			}
			u.handleKey(k)
		case m, ok := <-u.client.events:
			if !ok {
				u.message = "lost the trod daemon"
				u.client.events = nil
				u.state = nil
				u.runID = ""
				break
			}
			if m.Op == "state" && m.State != nil && m.State.ID == u.runID {
				u.setState(m.State)
			}
		case <-resize:
			u.scr.measure()
		}
		if !u.done {
			u.render()
		}
	}
}

func (u *ui) finish(exit int, quiet bool) {
	u.done, u.exit, u.quiet = true, exit, quiet
}

func (u *ui) returnToShell() {
	if u.runID != "" {
		u.client.call(message{Op: "release", Run: u.runID})
	}
	u.finish(exitToShell, false)
}

func (u *ui) handleKey(k key) {
	if u.question != nil {
		u.question.touched = true
	}
	if k.name != "ctrl-x" && u.confirmStop {
		u.confirmStop = false
		u.message = ""
	}
	switch k.name {
	case "click":
		u.click(k)
		return
	case "drag":
		if u.lastClick.y < len(u.rows) && u.rows[u.lastClick.y].drag != nil {
			u.rows[u.lastClick.y].drag(u.lastClick.x, k.x)
			u.picked = false
		}
		return
	}
	if u.runID == "" {
		u.pickerKey(k)
	} else {
		u.runKey(k)
	}
}

// click runs what was drawn under the pointer. Clicking twice on the same
// place confirms what the first click picked, as enter does.
func (u *ui) click(k key) {
	if u.picked && k.x == u.lastClick.x && k.y == u.lastClick.y && time.Since(u.lastClickAt) < 400*time.Millisecond {
		u.picked = false
		u.handleKey(key{name: "enter"})
		return
	}
	u.lastClick, u.lastClickAt, u.picked = k, time.Now(), false
	if k.y >= len(u.rows) {
		return
	}
	for _, c := range u.rows[k.y].clicks {
		if k.x >= c.from && k.x < c.to {
			u.picked = c.click()
		}
	}
}

func (u *ui) openPicker(notice string) {
	u.runID, u.state, u.question = "", nil, nil
	u.message = notice
	response, err := u.client.call(message{Op: "list", Paths: recipeRoots(), PID: u.opts.pid, Shell: u.opts.shell})
	if err != nil {
		u.message = err.Error()
		u.items = nil
		return
	}
	u.filter(response.Listing)
}

func (u *ui) filter(fresh *listing) {
	if fresh != nil {
		u.listing = fresh
	}
	l := u.listing
	u.items = nil
	if l == nil {
		return
	}
	terms := strings.Fields(strings.ToLower(string(u.query)))
	matches := func(text string) bool {
		text = strings.ToLower(text)
		for _, t := range terms {
			if !strings.Contains(text, t) {
				return false
			}
		}
		return true
	}
	for i := range l.Runs {
		r := &l.Runs[i]
		if matches(r.Recipe.Title + " " + r.Recipe.Topic + " " + r.Recipe.Name + " " + runStatus(r)) {
			u.items = append(u.items, pickItem{run: r})
		}
	}
	var matchedByDescription []pickItem
	for i := range l.Recipes {
		r := &l.Recipes[i]
		switch {
		case matches(r.Title + " " + r.Topic + " " + r.Name):
			u.items = append(u.items, pickItem{recipe: r})
		case matches(r.Title + " " + r.Topic + " " + r.Name + " " + r.About):
			matchedByDescription = append(matchedByDescription, pickItem{recipe: r})
		}
	}
	u.items = append(u.items, matchedByDescription...)
	for _, p := range l.Problems {
		if matches(p) {
			u.items = append(u.items, pickItem{problem: p})
		}
	}
	u.cursor = min(u.cursor, max(len(u.items)-1, 0))
}

func runStatus(r *runView) string {
	switch {
	case r.InUse:
		return "open in another terminal"
	case !r.Live:
		return "saved · resume where it stopped"
	case r.Pending == nil:
		return "working"
	}
	p := r.Pending
	switch p.Kind {
	case kindQuestion:
		return "waiting: " + p.Question
	case kindStep, kindTerminal:
		return "next: " + firstLine(p.Command)
	case kindFailed:
		return "failed: " + firstLine(p.Command)
	case kindUnknown:
		return "interrupted: " + firstLine(p.Command)
	case kindFinished:
		if p.Error != "" {
			return "stopped with an error"
		}
		return "finished"
	}
	return "working"
}

func (u *ui) pickerKey(k key) {
	switch k.name {
	case "esc", "ctrl-c", "ctrl-d":
		u.finish(exitToShell, false)
	case "up", "ctrl-p", "shift-tab":
		u.cursor = max(u.cursor-1, 0)
	case "down", "ctrl-n", "tab":
		u.cursor = min(u.cursor+1, max(len(u.items)-1, 0))
	case "backspace":
		if len(u.query) > 0 {
			u.query = u.query[:len(u.query)-1]
			u.filter(nil)
		}
	case "ctrl-u":
		u.query = nil
		u.filter(nil)
	case "rune", "paste":
		u.query = append(u.query, []rune(strings.ReplaceAll(k.text, "\n", " "))...)
		u.cursor = 0
		u.filter(nil)
	case "enter":
		u.open()
	case "ctrl-x":
		u.stopSelected()
	}
}

func (u *ui) open() {
	if u.cursor >= len(u.items) {
		return
	}
	item := u.items[u.cursor]
	var err error
	switch {
	case item.run != nil:
		err = u.attach(item.run.ID)
	case item.recipe != nil:
		var response message
		response, err = u.client.call(message{Op: "start", Paths: recipeRoots(), Recipe: item.recipe.Name, PID: u.opts.pid, Shell: u.opts.shell})
		if err == nil {
			u.runID = response.Run
		}
	}
	if err != nil {
		u.message = err.Error()
	}
}

func (u *ui) stopSelected() {
	if u.cursor >= len(u.items) || u.items[u.cursor].run == nil {
		return
	}
	if !u.confirmStop {
		u.confirmStop = true
		u.message = "press ctrl-x again to stop this run for good"
		return
	}
	u.confirmStop = false
	if _, err := u.client.call(message{Op: "stop", Run: u.items[u.cursor].run.ID, PID: u.opts.pid}); err != nil {
		u.openPicker(err.Error())
		return
	}
	u.openPicker("")
}

func (u *ui) attach(id string) error {
	u.runID = id
	_, err := u.client.call(message{Op: "attach", Run: id, PID: u.opts.pid, Shell: u.opts.shell})
	if err != nil {
		u.runID = ""
	}
	return err
}

func (u *ui) setState(state *runView) {
	if u.state != nil && state.Version < u.state.Version {
		return
	}
	u.state = state
	p := state.Pending
	if p == nil {
		return
	}
	switch p.Kind {
	case kindQuestion:
		if u.question == nil || u.question.seq != p.Seq {
			u.question = newQuestion(p)
		}
		if s := p.Suggestion; s != nil && s.Error == "" && !u.question.touched {
			chosen := u.question.chooseSpan(span{s.Line, s.Start, s.End})
			if chosen && p.Autopilot && s.isSure() {
				u.question.touched = true
				u.reply(p, reply{Answer: u.question.answer(), Action: "autopilot", Confidence: s.Confidence})
			}
		}
	case kindRefresh, kindQuery, kindGet:
		if !p.Executing {
			u.execute(p)
		}
	}
}

// execute hands a request to the shell: the overlay exits and the adapter
// sources the step file it leaves behind.
func (u *ui) execute(p *request) {
	if _, err := u.client.call(message{Op: "execute", Run: u.runID, Seq: p.Seq}); err != nil {
		u.message = err.Error()
		return
	}
	for _, pattern := range []string{"out-*", "err-*", "value-*"} {
		old, _ := filepath.Glob(filepath.Join(u.opts.channel, pattern))
		for _, path := range old {
			os.Remove(path)
		}
	}
	script := stepScript(u.opts.shell, p, u.opts.channel)
	err := os.WriteFile(filepath.Join(u.opts.channel, "step"), []byte(script), 0o600)
	if err == nil {
		err = writeJSONAtomically(filepath.Join(u.opts.channel, "state.json"),
			channelState{Run: u.runID, Seq: p.Seq, Kind: p.Kind, Capture: p.Capture})
	}
	if err != nil {
		u.message = "cannot hand the step to the shell: " + err.Error()
		return
	}
	if p.Kind == kindQuery || p.Kind == kindGet {
		u.render()
		u.finish(exitQuietStep, true)
	} else {
		u.finish(exitRunStep, false)
	}
}

func (u *ui) reply(p *request, r reply) {
	if _, err := u.client.call(message{Op: "reply", Run: u.runID, Seq: p.Seq, Reply: &r}); err != nil {
		u.message = err.Error()
	} else {
		u.message = ""
	}
}

func (u *ui) runKey(k key) {
	p := u.state.Pending
	if k.name == "ctrl-x" && (p == nil || p.Kind != kindFinished) {
		u.stopRun()
		return
	}
	if p == nil {
		if k.name == "esc" || k.name == "ctrl-c" {
			u.returnToShell()
		}
		return
	}
	send := func(r reply) { u.reply(p, r) }
	if k.name == "ctrl-b" && p.Back {
		send(reply{Action: "back"})
		return
	}
	switch p.Kind {
	case kindQuestion:
		u.questionKey(k, p, send)
	case kindStep, kindTerminal:
		switch k.name {
		case "enter":
			u.execute(p)
		case "ctrl-s":
			send(reply{Action: "skip"})
		case "esc", "ctrl-c":
			u.returnToShell()
		}
	case kindFailed, kindUnknown:
		switch k.name {
		case "enter":
			send(reply{Action: "retry"})
		case "ctrl-s":
			send(reply{Action: "continue"})
		case "esc", "ctrl-c":
			u.returnToShell()
		}
	case kindFinished:
		switch k.name {
		case "enter", "esc", "ctrl-c":
			u.client.call(message{Op: "ack", Run: u.runID})
			u.finish(exitToShell, false)
		}
	}
}

func (u *ui) stopRun() {
	if !u.confirmStop {
		u.confirmStop = true
		u.message = "press ctrl-x again to stop this run for good"
		return
	}
	u.client.call(message{Op: "stop", Run: u.runID, PID: u.opts.pid})
	u.finish(exitToShell, false)
}

type questionState struct {
	seq   int
	lines []string
	cands []span
	// dragged is the candidate a drag added, or -1. The next drag replaces it.
	dragged int
	first   int
	sel     int
	end     int
	typing  bool
	typed   []rune
	caret   int
	err     string
	// touched is set once the operator does anything, after which a
	// suggestion no longer moves the pick.
	touched bool
}

func newQuestion(p *request) *questionState {
	q := &questionState{seq: p.Seq, lines: cleanOutput(p.Output), sel: -1, dragged: -1}
	q.cands = findCandidates(q.lines, p.Expect)
	if len(q.cands) > 0 {
		q.sel = 0
		if looksLikeHeading(q.lines) {
			for i, c := range q.cands {
				if c.line > 0 {
					q.sel = i
					break
				}
			}
		}
		q.end = q.cands[q.sel].end
	}
	if q.sel < 0 {
		q.typing = true
	}
	return q
}

func looksLikeHeading(lines []string) bool {
	if len(lines) < 2 {
		return false
	}
	first := strings.TrimSpace(lines[0])
	return first != "" && first == strings.ToUpper(first) && strings.ToLower(first) != first
}

func (q *questionState) selection() string {
	if q.sel < 0 {
		return ""
	}
	c := q.cands[q.sel]
	return q.lines[c.line][c.start:q.end]
}

func (q *questionState) answer() string {
	if q.typing {
		return strings.TrimSpace(string(q.typed))
	}
	return q.selection()
}

func (q *questionState) choose(i int) {
	if i < 0 || i >= len(q.cands) {
		return
	}
	q.sel = i
	q.end = q.cands[i].end
}

// pickSpan picks exactly the text between start and end on a line, as
// dragged over with the mouse, leaving out spaces around it.
func (q *questionState) pickSpan(line, start, end int) {
	text := q.lines[line]
	for start < end && text[start] == ' ' {
		start++
	}
	for end > start && text[end-1] == ' ' {
		end--
	}
	if start == end {
		return
	}
	if q.dragged >= 0 {
		q.cands = slices.Delete(q.cands, q.dragged, q.dragged+1)
		q.dragged = -1
	}
	i := sort.Search(len(q.cands), func(i int) bool {
		c := q.cands[i]
		return c.line > line || c.line == line && c.start >= start
	})
	if i == len(q.cands) || q.cands[i].line != line || q.cands[i].start != start {
		q.cands = slices.Insert(q.cands, i, span{line, start, end})
		q.dragged = i
	}
	q.sel, q.end = i, end
	q.stopTyping()
}

// chooseSpan picks the value at a place in the output, if it is one, and
// reports whether it did.
func (q *questionState) chooseSpan(place span) bool {
	for i, c := range q.cands {
		if c == place {
			q.choose(i)
			q.stopTyping()
			return true
		}
	}
	return false
}

func (q *questionState) chooseLine(direction int) {
	if q.sel < 0 {
		return
	}
	current := q.cands[q.sel]
	target := -1
	for i, c := range q.cands {
		if direction < 0 && c.line < current.line && (target < 0 || c.line > q.cands[target].line) {
			target = i
		}
		if direction > 0 && c.line > current.line && (target < 0 || c.line < q.cands[target].line) {
			target = i
		}
	}
	if target < 0 {
		return
	}
	best := target
	for i, c := range q.cands {
		if c.line == q.cands[target].line && abs(c.start-current.start) < abs(q.cands[best].start-current.start) {
			best = i
		}
	}
	q.choose(best)
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func (q *questionState) startTyping(text string) {
	q.typing = true
	q.typed = append(q.typed[:q.caret], append([]rune(text), q.typed[q.caret:]...)...)
	q.caret += utf8.RuneCountInString(text)
}

func (q *questionState) stopTyping() {
	if q.sel >= 0 {
		q.typing = false
	}
	q.typed, q.caret = nil, 0
}

func (u *ui) questionKey(k key, p *request, send func(reply)) {
	q := u.question
	q.err = ""
	switch k.name {
	case "enter":
		answer := q.answer()
		if err := validateAnswer(p.Expect, answer); err != nil {
			q.err = err.Error()
			return
		}
		send(reply{Action: "answer", Answer: answer})
		return
	case "ctrl-r":
		if p.Refreshable {
			send(reply{Action: "refresh"})
		}
		return
	case "ctrl-c":
		u.returnToShell()
		return
	case "paste":
		text := strings.TrimSpace(k.text)
		text, _, _ = strings.Cut(text, "\n")
		q.startTyping(strings.TrimSpace(text))
		return
	case "rune":
		q.startTyping(k.text)
		return
	}
	if q.typing {
		switch k.name {
		case "esc", "up", "down":
			if k.name == "esc" && q.sel < 0 {
				u.returnToShell()
				return
			}
			q.stopTyping()
		case "backspace":
			if q.caret > 0 {
				q.typed = append(q.typed[:q.caret-1], q.typed[q.caret:]...)
				q.caret--
			}
			if len(q.typed) == 0 {
				q.stopTyping()
			}
		case "delete":
			if q.caret < len(q.typed) {
				q.typed = append(q.typed[:q.caret], q.typed[q.caret+1:]...)
			}
		case "left":
			q.caret = max(q.caret-1, 0)
		case "right":
			q.caret = min(q.caret+1, len(q.typed))
		case "home", "ctrl-a":
			q.caret = 0
		case "end", "ctrl-e":
			q.caret = len(q.typed)
		case "ctrl-u":
			q.typed, q.caret = nil, 0
		}
		return
	}
	switch k.name {
	case "esc":
		u.returnToShell()
	case "left", "shift-tab":
		q.choose(q.sel - 1)
	case "right", "tab":
		q.choose(q.sel + 1)
	case "up":
		q.chooseLine(-1)
	case "down":
		q.chooseLine(1)
	case "pgup":
		for range 10 {
			q.chooseLine(-1)
		}
	case "pgdn":
		for range 10 {
			q.chooseLine(1)
		}
	case "home":
		q.choose(0)
	case "end":
		q.choose(len(q.cands) - 1)
	case "shift-right":
		if q.sel >= 0 {
			text := q.lines[q.cands[q.sel].line]
			if q.end < len(text) {
				_, size := utf8.DecodeRuneInString(text[q.end:])
				q.end += size
			}
		}
	case "shift-left":
		if q.sel >= 0 {
			text := q.lines[q.cands[q.sel].line]
			_, size := utf8.DecodeLastRuneInString(text[:q.end])
			if q.end-size > q.cands[q.sel].start {
				q.end -= size
			}
		}
	}
}
