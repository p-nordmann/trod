package main

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	starlarkjson "go.starlark.net/lib/json"
	"go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
)

// What a run is waiting for.
const (
	kindStep     = "step"     // a visible shell block, run when the operator advances
	kindRefresh  = "refresh"  // a visible shell block rerun for a question
	kindTerminal = "terminal" // an interactive program that owns the terminal
	kindQuery    = "query"    // a quiet observation in the shell
	kindGet      = "get"      // a quiet read of a shell variable
	kindQuestion = "question"
	kindFailed   = "failed"  // a block exited non-zero
	kindUnknown  = "unknown" // the terminal vanished while a block ran
	kindFinished = "finished"
	kindPhase    = "phase" // the start of a phase, kept only in the log
)

var errStopped = errors.New("run stopped")

type binding struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type request struct {
	Seq         int         `json:"seq"`
	Kind        string      `json:"kind"`
	Command     string      `json:"command,omitempty"`
	Vars        []binding   `json:"vars,omitempty"`
	Capture     bool        `json:"capture,omitempty"`
	Name        string      `json:"name,omitempty"`
	Question    string      `json:"question,omitempty"`
	Output      string      `json:"output,omitempty"`
	Source      string      `json:"source,omitempty"`
	Expect      string      `json:"expect,omitempty"`
	Refreshable bool        `json:"refreshable,omitempty"`
	Status      int         `json:"status,omitempty"`
	Error       string      `json:"error,omitempty"`
	Problem     string      `json:"problem,omitempty"`
	Executing   bool        `json:"executing,omitempty"`
	Back        bool        `json:"back,omitempty"`
	Suggestion  *suggestion `json:"suggestion,omitempty"`
	Autopilot   bool        `json:"autopilot,omitempty"`
	reply       chan reply
	call        int
}

// A reply carries either the operator's decision or what the shell reported.
type reply struct {
	Action  string `json:"action,omitempty"`
	Answer  string `json:"answer,omitempty"`
	Status  int    `json:"status,omitempty"`
	Stdout  string `json:"stdout,omitempty"`
	Stderr  string `json:"stderr,omitempty"`
	Value   string `json:"value,omitempty"`
	Unset   bool   `json:"unset,omitempty"`
	Unknown bool   `json:"unknown,omitempty"`
	// Confidence is how sure Jev was of the answer autopilot took.
	Confidence float64 `json:"confidence,omitempty"`
}

type historyEntry struct {
	Mark string `json:"mark"`
	Text string `json:"text"`
}

type controller struct {
	pid       int
	started   string
	conn      *clientConn
	executing bool
}

type run struct {
	id       string
	recipe   recipeInfo
	revision string
	sources  []sourceFile
	started  time.Time
	onChange func()

	mu      sync.Mutex
	saved   bool
	phases  map[string]phaseRecord
	history []historyEntry
	notes   []string
	pending *request
	seq     int
	stopped bool
	done    bool
	ctrl    *controller
	thread  *starlark.Thread
	views   int
	// Every reply the recipe got, in order. Going back starts the recipe
	// again and replays the log up to the step before.
	log       []logEntry
	replay    []logEntry
	rewinding bool
	calls     int
	// wentBack is set by goBack until the request it lands on is asked, which
	// autopilot then leaves to the operator.
	wentBack bool
	// jevOff is set by jev(False) until jev(True), so questions in between
	// are not sent to Jev.
	jevOff bool
	lib    *library
}

// A logEntry is a request the recipe made, as a key that tells it apart from
// any other, with the reply it got. Requests made by one call to sh(),
// input() or terminal(), such as a step run again after it failed, share
// the call number.
type logEntry struct {
	kind, key string
	reply     reply
	call      int
}

func requestKey(req *request) string {
	return fmt.Sprintf("%q %q %q %q %v", req.Kind, req.Command, req.Question, req.Output, req.Vars)
}

func seenByOperator(kind string) bool {
	return kind == kindStep || kind == kindTerminal || kind == kindQuestion
}

func answeredByOperator(kind string) bool {
	return kind != kindRefresh && kind != kindQuery && kind != kindGet
}

type runView struct {
	ID       string         `json:"id"`
	Version  int            `json:"version"`
	Recipe   recipeInfo     `json:"recipe"`
	Revision string         `json:"revision"`
	Started  time.Time      `json:"started"`
	History  []historyEntry `json:"history,omitempty"`
	Notes    []string       `json:"notes,omitempty"`
	Pending  *request       `json:"pending,omitempty"`
	Saved    bool           `json:"saved,omitempty"`
	Live     bool           `json:"live,omitempty"`
	InUse    bool           `json:"in_use,omitempty"`
	Changed  bool           `json:"changed,omitempty"`
}

var builtinNames = map[string]bool{"sh": true, "input": true, "terminal": true, "shell": true, "phase": true, "note": true, "recipe_sources": true, "jev": true}

func (r *run) start(lib *library) {
	r.mu.Lock()
	r.lib = lib
	r.launch()
	r.mu.Unlock()
}

// launch runs the recipe from the top. It is called with r.mu held.
func (r *run) launch() {
	thread := &starlark.Thread{Name: r.id, Print: func(_ *starlark.Thread, msg string) { r.note(msg) }}
	r.thread = thread
	lib := r.lib
	go func() {
		for {
			globals, err := lib.instantiate(thread, r.builtins())
			if err == nil {
				fn, ok := globals[r.recipe.Name].(starlark.Callable)
				if !ok {
					err = fmt.Errorf("recipe %s is missing from this revision", r.recipe.Name)
				} else {
					_, err = starlark.Call(thread, fn, nil, nil)
				}
			}
			r.jevOff = false
			r.mu.Lock()
			again := r.rewinding && !r.stopped
			r.rewinding = false
			r.mu.Unlock()
			if !again {
				r.finish(err)
				return
			}
		}
	}()
}

// goBack takes the run back to the step or question before the one it waits
// for, or before the error that stopped it. What the steps did in the shell
// stays done. The phases are written first: if that fails, the run stays
// where it is.
func (r *run) goBack() error {
	r.mu.Lock()
	p := r.pending
	stoppedByError := p != nil && p.Kind == kindFinished && p.Error != "" && !r.stopped
	if p == nil || (p.reply == nil && !stoppedByError) || p.Executing || !answeredByOperator(p.Kind) {
		r.mu.Unlock()
		return fmt.Errorf("this step has already moved on")
	}
	last := r.lastSeen(p.call)
	if last < 0 {
		r.mu.Unlock()
		return fmt.Errorf("this is the first step")
	}
	var undonePhases []string
	for _, entry := range r.log[last:] {
		if entry.kind == kindPhase {
			undonePhases = append(undonePhases, entry.key)
		}
	}
	r.mu.Unlock()
	for _, name := range undonePhases {
		if err := r.savePhase(name, phaseRecord{}); err != nil {
			return err
		}
	}
	r.mu.Lock()
	if r.pending != p || r.stopped {
		r.mu.Unlock()
		return fmt.Errorf("this step has already moved on")
	}
	r.replay = append([]logEntry(nil), r.log[:last]...)
	r.log, r.history, r.notes, r.pending = nil, nil, nil, nil
	r.wentBack = true
	if stoppedByError {
		r.done = false
		r.launch()
	} else {
		r.rewinding = true
		close(p.reply)
	}
	r.mu.Unlock()
	r.notifyChange()
	return nil
}

// lastSeen is where in the log the last step or question the operator saw
// is, leaving out those of the current call, or -1. It is called with r.mu
// held.
func (r *run) lastSeen(current int) int {
	last := -1
	for i, entry := range r.log {
		if seenByOperator(entry.kind) && entry.call != current {
			last = i
		}
	}
	return last
}

func (r *run) finish(err error) {
	r.mu.Lock()
	r.done = true
	r.seq++
	finished := &request{Seq: r.seq, Kind: kindFinished}
	if err != nil {
		finished.Error = describeError(err)
		finished.Back = !r.stopped && r.lastSeen(0) >= 0
	}
	r.pending = finished
	stopped, saved := r.stopped, r.saved
	r.mu.Unlock()
	if saved && (err == nil || stopped) {
		forgetRun(r.id)
	}
	r.notifyChange()
}

func describeError(err error) string {
	var evalErr *starlark.EvalError
	if errors.As(err, &evalErr) {
		return evalErr.Backtrace()
	}
	return err.Error()
}

func (r *run) notifyChange() {
	if r.onChange != nil {
		r.onChange()
	}
}

func (r *run) makeView() runView {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.views++
	v := runView{ID: r.id, Version: r.views, Recipe: r.recipe, Revision: r.revision, Started: r.started, Saved: r.saved, Live: true}
	v.History = append(v.History, r.history...)
	v.Notes = append(v.Notes, r.notes...)
	if r.pending != nil {
		p := *r.pending
		v.Pending = &p
	}
	return v
}

// ask publishes what the recipe is waiting for and blocks until the operator
// or the shell answers, or the run is stopped.
func (r *run) ask(req *request) (reply, error) {
	var jev jevSettings
	if req.Kind == kindQuestion {
		cfg, _ := loadConfig()
		jev = cfg.Jev
	}
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return reply{}, errStopped
	}
	if len(r.replay) > 0 {
		next := r.replay[0]
		if next.key == requestKey(req) {
			r.replay = r.replay[1:]
			next.call = req.call
			r.log = append(r.log, next)
			if req.Kind != kindQuery && req.Kind != kindGet {
				r.notes = nil
			}
			r.mu.Unlock()
			return next.reply, nil
		}
		r.replay = nil
		r.notes = append(r.notes, "The recipe took another path than before, so trod stopped replaying here. Steps from here run as new, even if they ran before.")
	}
	r.seq++
	req.Seq = r.seq
	req.reply = make(chan reply, 1)
	req.Back = answeredByOperator(req.Kind) && r.lastSeen(req.call) >= 0
	useJev := req.Kind == kindQuestion && !r.jevOff && jev.Enabled && jev.APIKey != ""
	req.Autopilot = useJev && !r.wentBack && req.Problem == "" && slices.Contains(jev.Autopilot, r.recipe.Name)
	r.wentBack = false
	r.pending = req
	r.mu.Unlock()
	if useJev {
		go r.suggest(req, jev)
	}
	r.notifyChange()
	rep, ok := <-req.reply
	if !ok {
		return reply{}, errStopped
	}
	r.mu.Lock()
	r.log = append(r.log, logEntry{req.Kind, requestKey(req), rep, req.call})
	r.mu.Unlock()
	return rep, nil
}

func (r *run) resolve(seq int, rep reply) error {
	r.mu.Lock()
	p := r.pending
	if p == nil || p.Seq != seq || p.reply == nil {
		r.mu.Unlock()
		return fmt.Errorf("this step has already moved on")
	}
	r.pending = nil
	if p.Kind != kindQuery && p.Kind != kindGet {
		r.notes = nil
	}
	if r.ctrl != nil {
		r.ctrl.executing = false
	}
	r.mu.Unlock()
	p.reply <- rep
	r.notifyChange()
	return nil
}

func (r *run) stop() {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return
	}
	r.stopped = true
	p := r.pending
	if p != nil && p.reply != nil {
		r.pending = nil
	}
	thread := r.thread
	r.mu.Unlock()
	if p != nil && p.reply != nil {
		close(p.reply)
	}
	if thread != nil {
		thread.Cancel("stopped by the operator")
	}
	forgetRun(r.id)
}

func (r *run) note(text string) {
	r.mu.Lock()
	r.notes = append(r.notes, text)
	if len(r.notes) > 5 {
		r.notes = r.notes[len(r.notes)-5:]
	}
	r.mu.Unlock()
	r.notifyChange()
}

func (r *run) addHistory(mark, text string) {
	r.mu.Lock()
	r.history = append(r.history, historyEntry{Mark: mark, Text: text})
	if len(r.history) > 200 {
		r.history = r.history[len(r.history)-200:]
	}
	r.mu.Unlock()
}

// openElsewhere reports whether another live terminal drives the run.
// It is called with r.mu held.
func (r *run) openElsewhere(pid int) bool {
	return r.ctrl != nil && r.ctrl.pid != pid && (r.ctrl.conn != nil || r.ctrl.executing) && processAlive(r.ctrl.pid, r.ctrl.started)
}

func statusMark(status int) string {
	if status == 0 {
		return "✓"
	}
	return "✗"
}

func (r *run) builtins() starlark.StringDict {
	return starlark.StringDict{
		"sh":             starlark.NewBuiltin("sh", r.sh),
		"input":          starlark.NewBuiltin("input", r.input),
		"terminal":       starlark.NewBuiltin("terminal", r.terminal),
		"phase":          starlark.NewBuiltin("phase", r.phase),
		"note":           starlark.NewBuiltin("note", r.noteBuiltin),
		"recipe_sources": starlark.NewBuiltin("recipe_sources", listRecipeSources),
		"jev":            starlark.NewBuiltin("jev", r.switchJev),
		"shell": &starlarkstruct.Module{Name: "shell", Members: starlark.StringDict{
			"get":   starlark.NewBuiltin("shell.get", r.shellGet),
			"query": starlark.NewBuiltin("shell.query", r.shellQuery),
		}},
	}
}

func (r *run) switchJev(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var on bool
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "on", &on); err != nil {
		return nil, err
	}
	r.jevOff = !on
	return starlark.None, nil
}

func listRecipeSources(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if err := starlark.UnpackArgs(b.Name(), args, kwargs); err != nil {
		return nil, err
	}
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	var sources []starlark.Value
	for _, s := range cfg.Sources {
		sources = append(sources, starlarkstruct.FromStringDict(starlarkstruct.Default, starlark.StringDict{
			"name":   starlark.String(s.Name),
			"url":    starlark.String(s.URL),
			"branch": starlark.String(s.Branch),
			"folder": starlark.String(sourceFolder(s.Name)),
		}))
	}
	return starlark.NewList(sources), nil
}

// sh runs a visible block in the operator's shell. A failing block stops at a
// question: run it again, or carry on.
func (r *run) sh(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var command string
	var vars *starlark.Dict
	check, capture := true, true
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "command", &command, "vars?", &vars, "check?", &check, "capture?", &capture); err != nil {
		return nil, err
	}
	bindings, err := toBindings(vars)
	if err != nil {
		return nil, err
	}
	result := &shellResult{command: command, vars: bindings}
	call := r.newCall()
	for {
		rep, err := r.ask(&request{Kind: kindStep, Command: command, Vars: bindings, Capture: capture, call: call})
		if err != nil {
			return nil, err
		}
		if rep.Action == "skip" {
			r.addHistory("↷", command)
			return result, nil
		}
		if rep.Unknown {
			r.addHistory("?", command)
			choice, err := r.ask(&request{Kind: kindUnknown, Command: command, Vars: bindings, call: call})
			if err != nil {
				return nil, err
			}
			if choice.Action == "retry" {
				continue
			}
			result.status = -1
			return result, nil
		}
		result.stdout, result.status = rep.Stdout, rep.Status
		r.addHistory(statusMark(rep.Status), command)
		if rep.Status != 0 && check {
			choice, err := r.ask(&request{Kind: kindFailed, Command: command, Vars: bindings, Status: rep.Status, call: call})
			if err != nil {
				return nil, err
			}
			if choice.Action == "retry" {
				continue
			}
		}
		return result, nil
	}
}

func (r *run) input(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var question, expect string
	var from starlark.Value = starlark.None
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "question", &question, "pick_from?", &from, "expect?", &expect); err != nil {
		return nil, err
	}
	if expect != "" {
		if _, err := expectPreset(expect); err != nil {
			return nil, err
		}
	}
	base := request{Kind: kindQuestion, Question: question, Expect: expect, call: r.newCall()}
	var source *shellResult
	switch v := from.(type) {
	case starlark.NoneType:
	case starlark.String:
		base.Output = string(v)
	case *shellResult:
		source = v
		base.Output, base.Source, base.Vars, base.Refreshable = v.stdout, v.command, v.vars, true
	default:
		return nil, fmt.Errorf("input: pick_from must be the result of sh() or a string, not %s", from.Type())
	}
	for {
		req := base
		rep, err := r.ask(&req)
		if err != nil {
			return nil, err
		}
		if rep.Action == "refresh" && source != nil {
			output, err := r.refresh(source, base.call)
			if err != nil {
				return nil, err
			}
			if output != nil {
				base.Output = *output
			}
			base.Problem = ""
			continue
		}
		if err := validateAnswer(expect, rep.Answer); err != nil {
			base.Problem = err.Error()
			continue
		}
		if rep.Action == "autopilot" {
			r.addHistory("✦", fmt.Sprintf("%s  ·  %s  (Jev, %.0f%% sure)", rep.Answer, question, 100*rep.Confidence))
		} else {
			r.addHistory("→", rep.Answer+"  ·  "+question)
		}
		return starlark.String(rep.Answer), nil
	}
}

func (r *run) suggest(req *request, jev jevSettings) {
	s := suggestAnswer(jev, req.Question, req.Expect, req.Output)
	if s == nil {
		return
	}
	r.mu.Lock()
	req.Suggestion = s
	r.mu.Unlock()
	r.notifyChange()
}

func (r *run) refresh(source *shellResult, call int) (*string, error) {
	kind := kindRefresh
	if source.quiet {
		kind = kindQuery
	}
	for {
		rep, err := r.ask(&request{Kind: kind, Command: source.command, Vars: source.vars, Capture: true, call: call})
		if err != nil {
			return nil, err
		}
		if rep.Unknown {
			if kind == kindQuery {
				continue
			}
			return nil, nil
		}
		if kind == kindRefresh {
			r.addHistory(statusMark(rep.Status), source.command)
		}
		return &rep.Stdout, nil
	}
}

func (r *run) terminal(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var command string
	var vars *starlark.Dict
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "command", &command, "vars?", &vars); err != nil {
		return nil, err
	}
	bindings, err := toBindings(vars)
	if err != nil {
		return nil, err
	}
	call := r.newCall()
	for {
		rep, err := r.ask(&request{Kind: kindTerminal, Command: command, Vars: bindings, call: call})
		if err != nil {
			return nil, err
		}
		if rep.Action == "skip" {
			r.addHistory("↷", command)
			return starlark.MakeInt(0), nil
		}
		if rep.Unknown {
			r.addHistory("?", command)
			choice, err := r.ask(&request{Kind: kindUnknown, Command: command, Vars: bindings, call: call})
			if err != nil {
				return nil, err
			}
			if choice.Action == "retry" {
				continue
			}
			return starlark.MakeInt(-1), nil
		}
		r.addHistory(statusMark(rep.Status), command)
		return starlark.MakeInt(rep.Status), nil
	}
}

func (r *run) newCall() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	return r.calls
}

func (r *run) shellGet(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var name string
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "name", &name); err != nil {
		return nil, err
	}
	if !identPattern.MatchString(name) {
		return nil, fmt.Errorf("shell.get: %q is not a variable name", name)
	}
	for {
		rep, err := r.ask(&request{Kind: kindGet, Name: name})
		if err != nil {
			return nil, err
		}
		if rep.Unknown {
			continue
		}
		if rep.Unset {
			return starlark.None, nil
		}
		return starlark.String(rep.Value), nil
	}
}

func (r *run) shellQuery(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var command string
	var vars *starlark.Dict
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "command", &command, "vars?", &vars); err != nil {
		return nil, err
	}
	bindings, err := toBindings(vars)
	if err != nil {
		return nil, err
	}
	for {
		rep, err := r.ask(&request{Kind: kindQuery, Command: command, Vars: bindings})
		if err != nil {
			return nil, err
		}
		if rep.Unknown {
			continue
		}
		return &shellResult{command: command, vars: bindings, stdout: rep.Stdout, stderr: rep.Stderr, status: rep.Status, quiet: true}, nil
	}
}

func (r *run) noteBuiltin(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var text string
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "text", &text); err != nil {
		return nil, err
	}
	r.note(text)
	return starlark.None, nil
}

// phase runs fn once per saved run. Its completion and return value are
// written to disk, so a run resumed after a restart skips it.
func (r *run) phase(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var name string
	var fn starlark.Callable
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "name", &name, "function", &fn); err != nil {
		return nil, err
	}
	if err := r.makeSaved(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	record := r.phases[name]
	replayed := len(r.replay) > 0 && r.replay[0].kind == kindPhase && r.replay[0].key == name
	if replayed {
		r.replay = r.replay[1:]
	}
	if record.Done && !replayed {
		r.mu.Unlock()
		r.addHistory("✓", "phase "+name+" (saved)")
		return decodeJSON(thread, record.Value)
	}
	r.log = append(r.log, logEntry{kind: kindPhase, key: name})
	r.mu.Unlock()
	if err := r.savePhase(name, phaseRecord{}); err != nil {
		return nil, err
	}
	r.addHistory("▶", "phase "+name)
	value, err := starlark.Call(thread, fn, nil, nil)
	if err != nil {
		return nil, err
	}
	encoded, err := starlark.Call(thread, starlarkjson.Module.Members["encode"], starlark.Tuple{value}, nil)
	if err != nil {
		return nil, fmt.Errorf("phase %s returned a value that cannot be saved: %v", name, err)
	}
	raw := []byte(encoded.(starlark.String))
	if err := r.savePhase(name, phaseRecord{Done: true, Value: raw}); err != nil {
		return nil, err
	}
	r.addHistory("✓", "phase "+name)
	return decodeJSON(thread, raw)
}

func decodeJSON(thread *starlark.Thread, raw []byte) (starlark.Value, error) {
	if len(raw) == 0 {
		return starlark.None, nil
	}
	return starlark.Call(thread, starlarkjson.Module.Members["decode"], starlark.Tuple{starlark.String(raw)}, nil)
}

func (r *run) makeSaved() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.saved {
		return nil
	}
	err := saveRun(savedRun{ID: r.id, Recipe: r.recipe, Revision: r.revision, Sources: r.sources, Started: r.started})
	if err != nil {
		return fmt.Errorf("cannot save the run: %v", err)
	}
	r.saved = true
	r.phases = map[string]phaseRecord{}
	return nil
}

func (r *run) savePhase(name string, record phaseRecord) error {
	r.mu.Lock()
	r.phases[name] = record
	snapshot := map[string]phaseRecord{}
	for k, v := range r.phases {
		snapshot[k] = v
	}
	r.mu.Unlock()
	if err := savePhases(r.id, snapshot); err != nil {
		return fmt.Errorf("cannot save phase %s: %v", name, err)
	}
	return nil
}

func toBindings(vars *starlark.Dict) ([]binding, error) {
	if vars == nil {
		return nil, nil
	}
	var bindings []binding
	for _, item := range vars.Items() {
		name, ok := starlark.AsString(item[0])
		if !ok || !identPattern.MatchString(name) || strings.HasPrefix(name, "_") || reservedShellNames[name] {
			return nil, fmt.Errorf("vars: %s is not a usable shell variable name", item[0])
		}
		value, ok := starlark.AsString(item[1])
		if !ok {
			value = item[1].String()
		}
		bindings = append(bindings, binding{Name: name, Value: value})
	}
	sort.Slice(bindings, func(i, j int) bool { return bindings[i].Name < bindings[j].Name })
	return bindings, nil
}

// shellResult is what sh() and shell.query() return. input() can pick from
// it and rerun its command on request.
type shellResult struct {
	command string
	vars    []binding
	stdout  string
	stderr  string
	status  int
	quiet   bool
}

func (s *shellResult) String() string {
	return fmt.Sprintf("<result of %q: status %d>", firstLine(s.command), s.status)
}
func (s *shellResult) Type() string          { return "result" }
func (s *shellResult) Freeze()               {}
func (s *shellResult) Truth() starlark.Bool  { return s.status == 0 }
func (s *shellResult) Hash() (uint32, error) { return 0, fmt.Errorf("unhashable type: result") }
func (s *shellResult) AttrNames() []string {
	return []string{"command", "ok", "status", "stderr", "stdout"}
}
func (s *shellResult) Attr(name string) (starlark.Value, error) {
	switch name {
	case "command":
		return starlark.String(s.command), nil
	case "ok":
		return starlark.Bool(s.status == 0), nil
	case "status":
		return starlark.MakeInt(s.status), nil
	case "stderr":
		return starlark.String(s.stderr), nil
	case "stdout":
		return starlark.String(s.stdout), nil
	}
	return nil, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}
