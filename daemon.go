package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type message struct {
	ID      int      `json:"id,omitempty"`
	Op      string   `json:"op,omitempty"`
	Run     string   `json:"run,omitempty"`
	Seq     int      `json:"seq,omitempty"`
	Paths   []string `json:"paths,omitempty"`
	Recipe  string   `json:"recipe,omitempty"`
	Shell   string   `json:"shell,omitempty"`
	PID     int      `json:"pid,omitempty"`
	Reply   *reply   `json:"reply,omitempty"`
	Error   string   `json:"error,omitempty"`
	Listing *listing `json:"listing,omitempty"`
	State   *runView `json:"state,omitempty"`
	Version string   `json:"version,omitempty"`
	Busy    bool     `json:"busy,omitempty"`
}

var runIDPattern = regexp.MustCompile(`^[0-9a-f]{8}$`)

type listing struct {
	Recipes  []recipeInfo `json:"recipes,omitempty"`
	Problems []string     `json:"problems,omitempty"`
	Runs     []runView    `json:"runs,omitempty"`
}

type clientConn struct {
	conn net.Conn
	mu   sync.Mutex
	enc  *json.Encoder
}

func (c *clientConn) send(m message) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.enc.Encode(m)
}

// The daemon owns every live run of one user. It outlives the terminals
// that drive the runs, and exits once it has nothing left to do.
type daemon struct {
	mu        sync.Mutex
	attaching sync.Mutex
	runs      map[string]*run
	watchers  map[*clientConn]string
	idleSince time.Time
	lock      *os.File
	// identity is taken at start: once an upgrade replaces the binary, its
	// path names the new one.
	identity string
}

func runDaemon() error {
	identity := binaryIdentity()
	if err := makeRuntimeDir(); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(runtimeDir(), "daemon.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if !waitForLock(lock, 3*time.Second) {
		return nil
	}
	os.Remove(socketPath())
	listener, err := net.Listen("unix", socketPath())
	if err != nil {
		return err
	}
	os.Chmod(socketPath(), 0o600)
	os.WriteFile(filepath.Join(runtimeDir(), "daemon.pid"), []byte(strconv.Itoa(os.Getpid())), 0o600)
	signal.Ignore(syscall.SIGHUP, syscall.SIGINT, syscall.SIGPIPE)

	d := &daemon{runs: map[string]*run{}, watchers: map[*clientConn]string{}, idleSince: time.Now(), lock: lock, identity: identity}
	go d.watch()
	for {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}
		go d.serve(conn)
	}
}

// waitForLock waits for a daemon that is on its way out to let go.
func waitForLock(lock *os.File, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
	return true
}

// exit is called with d.mu held, so no request starts a run meanwhile. The
// socket goes first so clients spawn a successor, which waits for the lock.
func (d *daemon) exit() {
	os.Remove(socketPath())
	d.lock.Close()
	os.Exit(0)
}

// watch notices terminals that vanished in the middle of a step, and exits
// the daemon once it has been idle for a while.
func (d *daemon) watch() {
	for range time.Tick(300 * time.Millisecond) {
		d.mu.Lock()
		if len(d.runs) == 0 && len(d.watchers) == 0 && time.Since(d.idleSince) > 30*time.Second {
			d.exit()
		}
		runs := d.liveRuns()
		d.mu.Unlock()
		for _, r := range runs {
			r.mu.Lock()
			lost := r.ctrl != nil && r.ctrl.executing && !processAlive(r.ctrl.pid, r.ctrl.started)
			seq := 0
			if lost && r.pending != nil {
				seq = r.pending.Seq
			}
			if lost {
				r.ctrl = nil
			}
			r.mu.Unlock()
			if seq != 0 {
				r.resolve(seq, reply{Unknown: true})
			}
		}
	}
}

func (d *daemon) liveRuns() []*run {
	var runs []*run
	for _, r := range d.runs {
		runs = append(runs, r)
	}
	return runs
}

func (d *daemon) serve(conn net.Conn) {
	c := &clientConn{conn: conn, enc: json.NewEncoder(conn)}
	d.mu.Lock()
	d.watchers[c] = ""
	d.mu.Unlock()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 1<<20), 64<<20)
	for scanner.Scan() {
		var m message
		if err := json.Unmarshal(scanner.Bytes(), &m); err != nil {
			continue
		}
		response := d.handle(c, m)
		response.ID = m.ID
		if response.Op == "" {
			response.Op = "ok"
		}
		c.send(response)
		if response.Op == "quit" {
			d.mu.Lock()
			if len(d.runs) == 0 {
				d.exit()
			}
			d.mu.Unlock()
		}
	}
	conn.Close()
	d.disconnect(c)
}

func (d *daemon) disconnect(c *clientConn) {
	d.mu.Lock()
	id := d.watchers[c]
	delete(d.watchers, c)
	r := d.runs[id]
	if len(d.watchers) == 0 {
		d.idleSince = time.Now()
	}
	d.mu.Unlock()
	if r != nil {
		r.mu.Lock()
		if r.ctrl != nil && r.ctrl.conn == c {
			r.ctrl.conn = nil
			if !r.ctrl.executing {
				r.ctrl = nil
			}
		}
		r.mu.Unlock()
	}
}

func (d *daemon) handle(c *clientConn, m message) message {
	if m.Run != "" && !runIDPattern.MatchString(m.Run) {
		return message{Op: "error", Error: "bad run id"}
	}
	var err error
	switch m.Op {
	case "hello":
		d.mu.Lock()
		defer d.mu.Unlock()
		return message{Version: d.identity, Busy: len(d.runs) > 0}
	case "quit":
		return message{Op: "quit"}
	case "list":
		return message{Listing: d.list(m)}
	case "start":
		var id string
		id, err = d.start(c, m)
		if err == nil {
			return message{Run: id}
		}
	case "attach":
		err = d.attach(c, m)
	case "execute":
		err = d.execute(c, m)
	case "reply":
		err = d.reply(c, m)
	case "result":
		d.recordResult(m)
	case "release":
		d.release(c, m)
	case "stop":
		err = d.stop(m)
	case "ack":
		d.acknowledge(m.Run)
	default:
		err = fmt.Errorf("unknown request %q", m.Op)
	}
	if err != nil {
		return message{Op: "error", Error: err.Error()}
	}
	return message{}
}

func (d *daemon) list(m message) *listing {
	lib := buildLibrary(readSources(m.Paths))
	result := &listing{Recipes: lib.recipes, Problems: lib.problems}
	d.mu.Lock()
	runs := d.liveRuns()
	d.mu.Unlock()
	live := map[string]bool{}
	for _, r := range runs {
		v := r.makeView()
		r.mu.Lock()
		v.InUse = r.openElsewhere(m.PID)
		r.mu.Unlock()
		v.Changed = v.Revision != lib.revision
		v.History = nil
		live[v.ID] = true
		result.Runs = append(result.Runs, v)
	}
	for _, saved := range loadSavedRuns() {
		if live[saved.ID] {
			continue
		}
		v := runView{ID: saved.ID, Recipe: saved.Recipe, Revision: saved.Revision, Started: saved.Started, Saved: true}
		v.Changed = saved.Revision != lib.revision
		result.Runs = append(result.Runs, v)
	}
	sort.Slice(result.Runs, func(i, j int) bool { return result.Runs[i].Started.After(result.Runs[j].Started) })
	return result
}

func (d *daemon) start(c *clientConn, m message) (string, error) {
	lib := buildLibrary(readSources(m.Paths))
	recipe, ok := lib.find(m.Recipe)
	if !ok {
		return "", fmt.Errorf("no recipe named %s", m.Recipe)
	}
	if err := checkShell(recipe, m.Shell); err != nil {
		return "", err
	}
	r := &run{id: newID(), recipe: recipe, revision: lib.revision, sources: lib.sources, started: time.Now()}
	r.ctrl = &controller{pid: m.PID, started: processStartTime(m.PID), conn: c}
	d.adopt(r)
	d.mu.Lock()
	d.watchers[c] = r.id
	d.mu.Unlock()
	r.start(lib)
	return r.id, nil
}

func (d *daemon) adopt(r *run) {
	r.onChange = func() { d.broadcast(r) }
	d.mu.Lock()
	d.runs[r.id] = r
	d.mu.Unlock()
}

func checkShell(recipe recipeInfo, shell string) error {
	if len(recipe.Shells) == 0 {
		return nil
	}
	for _, s := range recipe.Shells {
		if s == shell {
			return nil
		}
	}
	return fmt.Errorf("%s needs %s", recipe.Title, strings.Join(recipe.Shells, " or "))
}

func (d *daemon) attach(c *clientConn, m message) error {
	d.attaching.Lock()
	defer d.attaching.Unlock()
	d.mu.Lock()
	r := d.runs[m.Run]
	d.mu.Unlock()
	if r == nil {
		var err error
		if r, err = d.resume(m.Run); err != nil {
			return err
		}
	}
	if err := checkShell(r.recipe, m.Shell); err != nil {
		return err
	}
	r.mu.Lock()
	if r.openElsewhere(m.PID) {
		r.mu.Unlock()
		return fmt.Errorf("this run is open in another terminal")
	}
	lostSeq := 0
	if r.pending != nil && r.pending.Executing {
		lostSeq = r.pending.Seq
	}
	r.ctrl = &controller{pid: m.PID, started: processStartTime(m.PID), conn: c}
	r.mu.Unlock()
	d.mu.Lock()
	d.watchers[c] = r.id
	d.mu.Unlock()
	if lostSeq != 0 {
		r.resolve(lostSeq, reply{Unknown: true})
	}
	state := r.makeView()
	c.send(message{Op: "state", State: &state})
	return nil
}

// resume restarts a saved run from the sources it started with. Completed
// phases return their saved values; everything else runs again.
func (d *daemon) resume(id string) (*run, error) {
	for _, saved := range loadSavedRuns() {
		if saved.ID != id {
			continue
		}
		lib := buildLibrary(saved.Sources)
		r := &run{id: saved.ID, recipe: saved.Recipe, revision: saved.Revision, sources: saved.Sources,
			started: saved.Started, saved: true, phases: loadPhases(saved.ID)}
		d.adopt(r)
		r.start(lib)
		return r, nil
	}
	return nil, fmt.Errorf("this run has ended")
}

func (d *daemon) findControlledRun(c *clientConn, id string) (*run, error) {
	d.mu.Lock()
	r := d.runs[id]
	d.mu.Unlock()
	if r == nil {
		return nil, fmt.Errorf("this run has ended")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctrl == nil || r.ctrl.conn != c {
		return nil, fmt.Errorf("this run is not open here")
	}
	return r, nil
}

func (d *daemon) execute(c *clientConn, m message) error {
	r, err := d.findControlledRun(c, m.Run)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.pending
	if p == nil || p.Seq != m.Seq {
		return fmt.Errorf("this step has already moved on")
	}
	switch p.Kind {
	case kindStep, kindRefresh, kindTerminal, kindQuery, kindGet:
	default:
		return fmt.Errorf("nothing to run in the shell")
	}
	p.Executing = true
	r.ctrl.executing = true
	return nil
}

func (d *daemon) reply(c *clientConn, m message) error {
	r, err := d.findControlledRun(c, m.Run)
	if err != nil {
		return err
	}
	if m.Reply == nil {
		return fmt.Errorf("empty reply")
	}
	r.mu.Lock()
	running := r.pending != nil && r.pending.Executing
	r.mu.Unlock()
	if running {
		return fmt.Errorf("the step is running in the shell")
	}
	if m.Reply.Action == "back" {
		return r.goBack()
	}
	return r.resolve(m.Seq, *m.Reply)
}

func (d *daemon) recordResult(m message) {
	d.mu.Lock()
	r := d.runs[m.Run]
	d.mu.Unlock()
	if r == nil || m.Reply == nil {
		return
	}
	r.mu.Lock()
	expected := r.pending != nil && r.pending.Seq == m.Seq && r.pending.Executing && r.ctrl != nil && r.ctrl.pid == m.PID
	r.mu.Unlock()
	if expected {
		r.resolve(m.Seq, *m.Reply)
	}
}

func (d *daemon) release(c *clientConn, m message) {
	d.mu.Lock()
	r := d.runs[m.Run]
	if d.watchers[c] == m.Run {
		d.watchers[c] = ""
	}
	d.mu.Unlock()
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.ctrl != nil && r.ctrl.conn == c && !r.ctrl.executing {
		r.ctrl = nil
	}
	r.mu.Unlock()
}

func (d *daemon) stop(m message) error {
	d.mu.Lock()
	r := d.runs[m.Run]
	d.mu.Unlock()
	if r == nil {
		forgetRun(m.Run)
		return nil
	}
	r.mu.Lock()
	busy := r.openElsewhere(m.PID)
	r.mu.Unlock()
	if busy {
		return fmt.Errorf("this run is open in another terminal")
	}
	r.stop()
	d.mu.Lock()
	delete(d.runs, m.Run)
	d.mu.Unlock()
	return nil
}

func (d *daemon) acknowledge(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if r := d.runs[id]; r != nil {
		r.mu.Lock()
		done := r.done
		r.mu.Unlock()
		if done {
			delete(d.runs, id)
		}
	}
}

func (d *daemon) broadcast(r *run) {
	d.mu.Lock()
	var targets []*clientConn
	for c, id := range d.watchers {
		if id == r.id {
			targets = append(targets, c)
		}
	}
	d.mu.Unlock()
	if len(targets) == 0 {
		return
	}
	state := r.makeView()
	for _, c := range targets {
		c.send(message{Op: "state", State: &state})
	}
}

// binaryIdentity tells this trod binary apart from an older or newer one.
func binaryIdentity() string {
	path := trodBinary()
	info, err := os.Stat(path)
	if err != nil {
		return path
	}
	return fmt.Sprintf("%s %d %d", path, info.Size(), info.ModTime().UnixNano())
}

func newID() string {
	b := make([]byte, 4)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func processAlive(pid int, started string) bool {
	err := syscall.Kill(pid, 0)
	if err != nil && !errors.Is(err, syscall.EPERM) {
		return false
	}
	return started == "" || processStartTime(pid) == started
}

type daemonClient struct {
	conn    net.Conn
	mu      sync.Mutex
	enc     *json.Encoder
	nextID  int
	waiting map[int]chan message
	events  chan message
	lost    bool
}

// dialDaemon connects to the daemon, starting one if needed. A daemon left
// over from another trod binary is replaced unless it still holds runs.
func dialDaemon() (*daemonClient, error) {
	for range 3 {
		c, err := connectDaemon()
		if err != nil {
			return nil, err
		}
		hello, err := c.call(message{Op: "hello"})
		if err == nil && (hello.Version == binaryIdentity() || hello.Busy) || err != nil && !c.isLost() {
			return c, nil
		}
		if err == nil {
			c.call(message{Op: "quit"})
		}
		c.close()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(socketPath()); err != nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	return nil, fmt.Errorf("cannot reach the trod daemon")
}

func connectDaemon() (*daemonClient, error) {
	if err := makeRuntimeDir(); err != nil {
		return nil, err
	}
	conn, err := net.Dial("unix", socketPath())
	if err != nil {
		if err := spawnDaemon(); err != nil {
			return nil, err
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			conn, err = net.Dial("unix", socketPath())
			if err == nil || time.Now().After(deadline) {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		if err != nil {
			return nil, fmt.Errorf("cannot reach the trod daemon: %v", err)
		}
	}
	c := &daemonClient{conn: conn, enc: json.NewEncoder(conn), waiting: map[int]chan message{}, events: make(chan message, 64)}
	go c.read()
	return c, nil
}

func spawnDaemon() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	logFile, err := os.OpenFile(filepath.Join(runtimeDir(), "daemon.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer logFile.Close()
	cmd := exec.Command(exe, "daemon")
	cmd.Stdout, cmd.Stderr = logFile, logFile
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func (c *daemonClient) read() {
	scanner := bufio.NewScanner(c.conn)
	scanner.Buffer(make([]byte, 1<<20), 64<<20)
	for scanner.Scan() {
		var m message
		if err := json.Unmarshal(scanner.Bytes(), &m); err != nil {
			continue
		}
		if m.ID == 0 {
			c.events <- m
			continue
		}
		c.mu.Lock()
		waiter := c.waiting[m.ID]
		delete(c.waiting, m.ID)
		c.mu.Unlock()
		if waiter != nil {
			waiter <- m
		}
	}
	c.mu.Lock()
	c.lost = true
	for id, waiter := range c.waiting {
		waiter <- message{Error: "lost the trod daemon"}
		delete(c.waiting, id)
	}
	c.mu.Unlock()
	close(c.events)
}

func (c *daemonClient) call(m message) (message, error) {
	c.mu.Lock()
	if c.lost {
		c.mu.Unlock()
		return message{}, fmt.Errorf("lost the trod daemon")
	}
	c.nextID++
	m.ID = c.nextID
	waiter := make(chan message, 1)
	c.waiting[m.ID] = waiter
	err := c.enc.Encode(m)
	c.mu.Unlock()
	if err != nil {
		return message{}, fmt.Errorf("lost the trod daemon: %v", err)
	}
	select {
	case response := <-waiter:
		if response.Error != "" {
			return response, errors.New(response.Error)
		}
		return response, nil
	case <-time.After(15 * time.Second):
		return message{}, fmt.Errorf("the trod daemon did not answer")
	}
}

func (c *daemonClient) isLost() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lost
}

func (c *daemonClient) close() { c.conn.Close() }
