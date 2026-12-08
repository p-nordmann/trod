package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mattn/go-runewidth"
)

// These tests drive real bash, zsh and fish sessions inside tmux, with
// trod's recipes, those in testdata/recipes, and fake versions of nmcli, ip,
// ssh and friends.

var binDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "trod-bin")
	if err != nil {
		panic(err)
	}
	build := exec.Command("go", "build", "-race", "-o", filepath.Join(dir, "trod"), ".")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		panic(err)
	}
	binDir = dir
	os.Setenv("PATH", systemPath())
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type testEnv struct {
	t    *testing.T
	root string
	vars []string
	// Sessions are 120x40 and hide tmux from the shell unless told otherwise.
	width, height int
	insideTmux    bool
}

func newEnv(t *testing.T) *testEnv {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux is not installed")
	}
	root := t.TempDir()
	for _, dir := range []string{"run", "state", "home", "fake", "work", "recipes"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, from := range []string{"recipes", "testdata/recipes"} {
		entries, _ := os.ReadDir(from)
		for _, entry := range entries {
			data, _ := os.ReadFile(filepath.Join(from, entry.Name()))
			os.WriteFile(filepath.Join(root, "recipes", entry.Name()), data, 0o600)
		}
	}
	fakes, _ := filepath.Abs("testdata/fakes")
	e := &testEnv{t: t, root: root, width: 120, height: 40, vars: []string{
		"PATH=" + fakes + ":" + binDir + ":" + systemPath(),
		"XDG_RUNTIME_DIR=" + filepath.Join(root, "run"),
		"XDG_STATE_HOME=" + filepath.Join(root, "state"),
		"XDG_CONFIG_HOME=" + filepath.Join(root, "home", ".config"),
		"HOME=" + filepath.Join(root, "home"),
		"FAKE_STATE=" + filepath.Join(root, "fake"),
		"TEST_ROOT=" + filepath.Join(root, "work"),
		"TROD_PATH=" + filepath.Join(root, "recipes"),
		"TERM=xterm-256color",
		"LANG=C.UTF-8",
		"GORACE=atexit_sleep_ms=0 log_path=" + filepath.Join(root, "race"),
	}}
	t.Cleanup(e.stopDaemon)
	t.Cleanup(e.checkRaces)
	return e
}

// systemPath is PATH without the folders under the home folder of whoever
// runs the tests, except the one Go is in: what they installed for
// themselves, such as their own trod, stays out of the tests. The tests
// look programs up on it too, so they find a shell only where the sessions
// they open find it.
func systemPath() string {
	home, _ := os.UserHomeDir()
	goBinary, _ := exec.LookPath("go")
	var dirs []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == filepath.Dir(goBinary) || !strings.HasPrefix(dir, home+"/") {
			dirs = append(dirs, dir)
		}
	}
	return strings.Join(dirs, ":")
}

func (e *testEnv) checkRaces() {
	reports, _ := filepath.Glob(filepath.Join(e.root, "race*"))
	for _, report := range reports {
		data, _ := os.ReadFile(report)
		e.t.Errorf("data race:\n%s", data)
	}
}

func (e *testEnv) stopDaemon() {
	data, err := os.ReadFile(filepath.Join(e.root, "run", "trod", "daemon.pid"))
	if err == nil {
		if pid, err := strconv.Atoi(string(data)); err == nil {
			syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}

// restart simulates a reboot: the daemon dies and the runtime folder is wiped.
func (e *testEnv) restart() {
	e.stopDaemon()
	time.Sleep(100 * time.Millisecond)
	os.RemoveAll(filepath.Join(e.root, "run"))
	os.MkdirAll(filepath.Join(e.root, "run"), 0o700)
}

func (e *testEnv) setNeighbours(text string) {
	os.WriteFile(filepath.Join(e.root, "fake", "neigh"), []byte(text), 0o600)
}

func (e *testEnv) calls() string {
	data, _ := os.ReadFile(filepath.Join(e.root, "fake", "calls"))
	return string(data)
}

func availableShells(t *testing.T) []string {
	var shells []string
	for _, shell := range []string{"bash", "zsh", "fish"} {
		if _, err := exec.LookPath(shell); err == nil {
			shells = append(shells, shell)
		}
	}
	return shells
}

type session struct {
	e      *testEnv
	socket string
	prompt string
	shell  int
}

var sessionCount int

func (e *testEnv) open(shell string) *session { return e.openWith(shell, "") }

// openWith starts shell, running setup before the adapter is loaded.
func (e *testEnv) openWith(shell, setup string) *session {
	sessionCount++
	s := &session{e: e, socket: fmt.Sprintf("trod-test-%d-%d", os.Getpid(), sessionCount)}
	rc := filepath.Join(e.root, "home", fmt.Sprintf("rc-%d", sessionCount))
	var command string
	switch shell {
	case "bash":
		s.prompt = "$ "
		os.WriteFile(rc, []byte("PS1='$ '\nHISTFILE=$HOME/.bash_history\n"+setup+"\neval \"$(trod init bash)\"\n"), 0o600)
		command = "bash --rcfile " + rc + " -i"
	case "zsh":
		s.prompt = "% "
		zdot := filepath.Join(e.root, "home", "zsh")
		os.MkdirAll(zdot, 0o700)
		os.WriteFile(filepath.Join(zdot, ".zshrc"), []byte("PS1='%% '\nHISTFILE=$HOME/.zsh_history\nHISTSIZE=100\nSAVEHIST=100\n"+setup+"\neval \"$(trod init zsh)\"\n"), 0o600)
		command = "env ZDOTDIR=" + zdot + " zsh -d -i"
	case "fish":
		s.prompt = "> "
		os.WriteFile(rc, []byte("function fish_prompt; echo -n '> '; end\nfunction fish_greeting; end\n"+setup+"\ntrod init fish | source\n"), 0o600)
		command = "fish --no-config -C 'source " + rc + "'"
	}
	e.launch(s, command)
	return s
}

// openInstalled starts shell the way a new terminal does, reading only its
// usual startup files under the test's home folder.
func (e *testEnv) openInstalled(shell string) *session {
	sessionCount++
	s := &session{e: e, socket: fmt.Sprintf("trod-test-%d-%d", os.Getpid(), sessionCount)}
	command := map[string]string{"bash": "bash -i", "zsh": "zsh -d -i", "fish": "fish -i"}[shell]
	s.prompt = map[string]string{"bash": "$ ", "zsh": "% ", "fish": "> "}[shell]
	e.launch(s, command)
	return s
}

func (e *testEnv) launch(s *session, command string) {
	launcher := filepath.Join(e.root, "home", fmt.Sprintf("launch-%d", sessionCount))
	script := "#!/bin/sh\n"
	for _, v := range e.vars {
		name, value, _ := strings.Cut(v, "=")
		script += "export " + name + "=" + fishQuote(value) + "\n"
	}
	script += "unset ZDOTDIR\n"
	if !e.insideTmux {
		script += "unset TMUX TMUX_PANE\n"
	}
	script += "cd " + fishQuote(filepath.Join(e.root, "work")) + " && exec " + command + "\n"
	os.WriteFile(launcher, []byte(script), 0o700)
	args := []string{"-f", "/dev/null", "-L", s.socket, "new-session", "-d", "-x", strconv.Itoa(e.width), "-y", strconv.Itoa(e.height), launcher}
	if out, err := exec.Command("tmux", args...).CombinedOutput(); err != nil {
		e.t.Fatalf("tmux: %v: %s", err, out)
	}
	s.shell, _ = strconv.Atoi(strings.TrimSpace(s.tmux("display-message", "-p", "#{pane_pid}")))
	e.t.Cleanup(s.close)
	s.waitUntil([]string{strings.TrimSpace(s.prompt)}, func(screen, prompt string) bool {
		for _, row := range strings.Split(screen, "\n") {
			if strings.HasSuffix(row, prompt) {
				return true
			}
		}
		return false
	})
}

func (s *session) tmux(args ...string) string {
	out, _ := exec.Command("tmux", append([]string{"-L", s.socket}, args...)...).Output()
	return string(out)
}

func (s *session) keys(keys ...string) {
	s.tmux(append([]string{"send-keys"}, keys...)...)
	time.Sleep(50 * time.Millisecond)
}

func (s *session) text(text string) {
	s.tmux("send-keys", "-l", text)
	time.Sleep(50 * time.Millisecond)
}

// click clicks with the left button where the screen first shows text. With
// times 2, it is a double click.
func (s *session) click(text string, times int) {
	s.e.t.Helper()
	x, y := s.find(text)
	press := fmt.Sprintf("\x1b[<0;%d;%dM\x1b[<0;%d;%dm", x, y, x, y)
	s.mouse(strings.Repeat(press, times))
}

// drag holds the left button down over text where the screen first shows it.
func (s *session) drag(text string) {
	s.e.t.Helper()
	x, y := s.find(text)
	end := x + runewidth.StringWidth(text) - 1
	s.mouse(fmt.Sprintf("\x1b[<0;%d;%dM\x1b[<32;%d;%dM\x1b[<32;%d;%dM\x1b[<0;%d;%dm", x, y, x+1, y, end, y, end, y))
}

// find returns the column and row, counted from 1, where the screen first
// shows text.
func (s *session) find(text string) (int, int) {
	s.e.t.Helper()
	for y, row := range strings.Split(s.screen(), "\n") {
		if x := strings.Index(row, text); x >= 0 {
			return runewidth.StringWidth(row[:x]) + 1, y + 1
		}
	}
	s.e.t.Fatalf("%q is not on the screen:\n%s", text, s.screen())
	return 0, 0
}

// mouse sends mouse reports the way a terminal does.
func (s *session) mouse(reports string) {
	s.tmux(append([]string{"send-keys", "-H"}, strings.Fields(fmt.Sprintf("% x", reports))...)...)
	time.Sleep(50 * time.Millisecond)
}

func (s *session) screen() string { return s.tmux("capture-pane", "-p") }

func (s *session) scrollback() string { return s.tmux("capture-pane", "-p", "-S", "-") }

// close ends the terminal the way closing its window does, and waits for the
// shell to finish writing its history.
func (s *session) close() {
	s.tmux("kill-server")
	deadline := time.Now().Add(3 * time.Second)
	for s.shell > 0 && syscall.Kill(s.shell, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
}

func (s *session) waitFor(texts ...string) string {
	s.e.t.Helper()
	return s.waitUntil(texts, func(screen, text string) bool { return strings.Contains(screen, text) })
}

// waitForWrapped is waitFor for text the tray may wrap over several rows.
func (s *session) waitForWrapped(texts ...string) string {
	s.e.t.Helper()
	return s.waitUntil(texts, func(screen, text string) bool {
		return strings.Contains(strings.Join(strings.Fields(screen), " "), strings.Join(strings.Fields(text), " "))
	})
}

func (s *session) waitUntil(texts []string, shows func(screen, text string) bool) string {
	s.e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		screen := s.screen()
		found := true
		for _, text := range texts {
			found = found && shows(screen, text)
		}
		if found {
			return screen
		}
		if time.Now().After(deadline) {
			s.e.t.Fatalf("timed out waiting for %q on screen:\n%s", texts, screen)
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// waitForCommand waits until the shell runs program.
func (s *session) waitForCommand(program string) {
	s.e.t.Helper()
	shell := strings.TrimSpace(s.tmux("display-message", "-p", "#{pane_pid}"))
	deadline := time.Now().Add(10 * time.Second)
	for exec.Command("pgrep", "-P", shell, "-x", program).Run() != nil {
		if time.Now().After(deadline) {
			s.e.t.Fatalf("timed out waiting for %s to run:\n%s", program, s.screen())
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// waitForNoCommand waits until the shell no longer runs program.
func (s *session) waitForNoCommand(program string) {
	s.e.t.Helper()
	shell := strings.TrimSpace(s.tmux("display-message", "-p", "#{pane_pid}"))
	deadline := time.Now().Add(10 * time.Second)
	for exec.Command("pgrep", "-P", shell, "-x", program).Run() == nil {
		if time.Now().After(deadline) {
			s.e.t.Fatalf("timed out waiting for %s to end:\n%s", program, s.screen())
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func (s *session) waitForFile(path string) {
	s.e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			s.e.t.Fatalf("timed out waiting for %s:\n%s", path, s.screen())
		}
		time.Sleep(30 * time.Millisecond)
	}
}

func (s *session) waitGone(text string) {
	s.e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for strings.Contains(s.screen(), text) {
		if time.Now().After(deadline) {
			s.e.t.Fatalf("timed out waiting for %q to go:\n%s", text, s.screen())
		}
		time.Sleep(30 * time.Millisecond)
	}
}

// run types a command at the prompt and returns the screen once marker shows.
func (s *session) run(command, marker string) string {
	s.e.t.Helper()
	s.text(command)
	s.keys("Enter")
	return s.waitFor(marker)
}

func (s *session) openOverlay() {
	s.e.t.Helper()
	s.keys("C-g")
	s.waitFor("◆ trod")
}

func (s *session) startRecipe(search, title string) {
	s.e.t.Helper()
	s.openOverlay()
	s.text(search)
	s.waitFor("▸ " + title)
	s.keys("Enter")
}

// pickInterface walks the Kria recipe up to the address question.
func pickInterface(s *session) {
	s.e.t.Helper()
	s.startRecipe("connect kria", "Connect to a Kria board")
	s.waitFor("Plug the board into a free Ethernet port", "nmcli device status", "NEXT STEP")
	s.keys("Enter")
	s.waitFor("? Which Ethernet port connects to the Kria?",
		"enx00e04c680001  ethernet  disconnected  --",
		"Answer  wlp2s0")
	s.keys("Down", "Down")
	s.waitFor("Answer  enx00e04c680001")
	s.keys("Enter")
	s.waitFor("nmcli connection add type ethernet", "profile=shared-enx00e04c680001")
	s.keys("Enter")
	s.waitFor(`nmcli connection up "$profile"`)
	s.keys("Enter")
	s.waitFor(`ip neigh show dev "$iface"`, "with iface=enx00e04c680001")
	s.keys("Enter")
	s.waitFor("? Which address belongs to the board?")
}

func TestAuthorAndDiscover(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newEnv(t)
			e.setNeighbours("")
			s := e.open(shell)
			s.openOverlay()
			s.waitFor("Connect to a Kria board", "Open the Kria serial console", "Set up a Framework laptop")
			s.text("kria")
			s.waitGone("Set up a Framework laptop")
			s.keys("Escape")
			s.waitGone("◆ trod")

			pickInterface(s)
			s.waitFor("(no output)")
			if got := strings.Count(e.calls(), "nmcli connection add"); got != 1 {
				t.Fatalf("created %d profiles, want 1:\n%s", got, e.calls())
			}
		})
	}
}

func TestDetachAndReattach(t *testing.T) {
	shells := availableShells(t)
	e := newEnv(t)
	e.setNeighbours("10.42.0.5 lladdr 00:0a:35:00:00:05 FAILED\n")
	first := e.open("bash")
	pickInterface(first)
	first.waitFor("10.42.0.5 lladdr 00:0a:35:00:00:05 FAILED")
	first.close()

	e.setNeighbours("10.42.0.17 lladdr 3c:52:82:11:aa:02 STALE\n10.42.0.23 lladdr 00:0a:35:00:22:01 REACHABLE\n")
	second := e.open(shells[len(shells)-1])
	second.openOverlay()
	second.waitFor("↻ Connect to a Kria board", "waiting: Which address belongs to the board?")
	second.keys("Enter")
	second.waitFor("? Which address belongs to the board?", "10.42.0.5 lladdr 00:0a:35:00:00:05 FAILED")
	second.keys("C-r")
	second.waitFor("10.42.0.23 lladdr 00:0a:35:00:22:01 REACHABLE", "Answer  10.42.0.17")
	second.keys("Down")
	second.waitFor("Answer  10.42.0.23")
	second.keys("Enter")
	second.waitFor(`ssh "root@$address"`, "with address=10.42.0.23")
	second.keys("Enter")
	second.waitFor("fake ssh connected to root@10.42.0.23", "remote$")
	second.text("hostname")
	second.keys("Enter")
	second.waitFor("✓ Finished")
	second.keys("Enter")
	second.waitGone("✓ Finished")
	second.waitFor("remote got: hostname")

	if got := strings.Count(e.calls(), "nmcli connection add"); got != 1 {
		t.Fatalf("created %d profiles, want 1:\n%s", got, e.calls())
	}
	if !strings.Contains(e.calls(), "ip neigh show dev enx00e04c680001") {
		t.Fatalf("refresh did not use the interface picked in the first terminal:\n%s", e.calls())
	}
}

func TestRespectLiveShell(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newEnv(t)
			s := e.open(shell)
			s.text("echo half typed")
			s.keys("Left", "Left", "Left")
			s.startRecipe("live", "Respect the live shell")
			s.waitFor(`cd "$TEST_ROOT/dir with spaces"`)
			s.keys("Enter")
			s.waitFor("? Change LIVE_LOCAL by hand")
			s.keys("Escape")
			s.waitGone("◆ trod")

			s.text("X")
			s.waitFor(s.prompt + "echo half tyXped")
			s.keys("C-e", "C-u")
			s.run(`printf '<%s>\n' "$PWD" "$LIVE_EXPORTED"`, "<set by the step>")
			s.waitFor("<" + filepath.Join(e.root, "work", "dir with spaces") + ">")
			s.run(`sh -c 'echo "child sees $LIVE_EXPORTED"'`, "child sees set by the step")
			if shell == "fish" {
				s.run(`set -g LIVE_LOCAL "typed by hand"; echo changed`, "changed")
			} else {
				s.run(`LIVE_LOCAL="typed by hand"; echo changed`, "changed")
			}

			s.openOverlay()
			s.waitFor("waiting: Change LIVE_LOCAL by hand")
			s.keys("Enter")
			s.waitFor("? Change LIVE_LOCAL by hand")
			s.text("ok")
			s.keys("Enter")
			s.waitForWrapped("Quiet query saw", "dir with spaces|set by the step", "LIVE_LOCAL=typed by hand")
			s.text("ok")
			s.keys("Enter")
			s.waitFor("✓ Finished")
			s.keys("Enter")
			s.waitGone("✓ Finished")

			history := map[string]string{"bash": "history", "zsh": "fc -ln 1", "fish": "history"}[shell]
			screen := s.run(history+" | grep -c -e 'tro[d]' -e '%s[|]%s' | sed 's/^/hi''ts:/'", "hits:")
			if !strings.Contains(screen, "hits:0") {
				t.Fatalf("overlay or quiet query ended up in history:\n%s", screen)
			}
			scrollback := s.scrollback()
			for _, leftover := range []string{"back to shell", "◆ trod", "printf \"%s|%s\""} {
				if strings.Contains(scrollback, leftover) {
					t.Fatalf("scrollback holds %q:\n%s", leftover, scrollback)
				}
			}
			if !strings.Contains(scrollback, `› mkdir -p "$TEST_ROOT/dir with spaces"`) {
				t.Fatalf("scrollback lost the step:\n%s", scrollback)
			}
		})
	}
}

func TestInterruptedStep(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newEnv(t)
			setup := map[string]string{
				"bash": "trap 'echo my-int-trap' INT",
				"zsh":  "setopt ERR_RETURN\ntrap 'echo my-int-trap' INT",
			}[shell]
			s := e.openWith(shell, setup)
			if shell == "fish" {
				s.startRecipe("interrupt_fish", "Interrupt steps of several commands in fish")
			} else {
				s.startRecipe("interrupt_posix", "Interrupt steps of several commands")
			}
			for _, place := range []string{"condition", "loop", "function"} {
				s.waitFor("NEXT STEP", "after the "+place)
				s.keys("Enter")
				s.waitForCommand("sleep")
				s.keys("C-c")
				s.waitFor("FAILED with status 130")
				s.keys("C-s")
			}
			s.waitFor("NEXT STEP", "sleep 300 &")
			s.keys("Enter")
			s.waitFor("? Interrupted?")
			s.text("yes")
			s.keys("Enter")
			s.waitFor("✓ Finished")
			s.keys("Enter")
			s.waitGone("✓ Finished")
			if scrollback := s.scrollback(); strings.Contains(scrollback, "\nafter the") {
				t.Fatalf("ctrl-c stopped only one command, not the step:\n%s", scrollback)
			}
			if shell != "fish" {
				s.run("fg", "sleep 300")
				s.waitForCommand("sleep")
				s.keys("C-c")
				s.waitForNoCommand("sleep")
				s.run("jobs | grep -c sleep | sed 's/^/jobs-le''ft:/'", "jobs-left:0")
				s.run("trap | sed 's/^/tr''ap:/'", "trap:trap -- 'echo my-int-trap'")
			}

			s.startRecipe("slow", "Wait for a slow command")
			s.waitFor("sleep 30")
			s.keys("Enter")
			s.waitForCommand("sleep")
			s.keys("C-c")
			s.waitFor("FAILED with status 130")
			s.keys("Enter")
			s.waitFor("NEXT STEP")
			s.keys("Enter")
			s.waitForCommand("sleep")
			s.keys("C-c")
			s.waitFor("FAILED with status 130")
			s.keys("Enter")
			s.waitFor("NEXT STEP")
			s.keys("Enter")
			s.waitForCommand("sleep")
			if strings.Contains(s.scrollback(), "\nafter the sleep") {
				t.Fatalf("ctrl-c stopped only the sleep, not the step:\n%s", s.scrollback())
			}
			s.close()

			other := e.open(shell)
			other.openOverlay()
			other.waitFor("Wait for a slow command")
			other.keys("Enter")
			other.waitFor("its outcome is unknown")
			other.keys("Escape")
			other.waitGone("its outcome is unknown")
			other.openOverlay()
			other.waitFor("interrupted: sleep 30")
			other.keys("Enter")
			other.waitFor("its outcome is unknown")
			other.keys("C-s")
			other.waitFor("? Did the wait finish?")
		})
	}
}

// TestRuntimeFolderOthersCanOpen refuses a daemon folder that others can
// open, as one another user made first in a shared /tmp would be.
func TestRuntimeFolderOthersCanOpen(t *testing.T) {
	e := newEnv(t)
	os.Mkdir(filepath.Join(e.root, "run", "trod"), 0o755)
	os.Chmod(filepath.Join(e.root, "run", "trod"), 0o755)
	s := e.open("bash")
	s.keys("C-g")
	s.waitFor("must be a folder that only you can open")
}

func TestRecoverAcrossRestart(t *testing.T) {
	shells := availableShells(t)
	e := newEnv(t)
	s := e.open("bash")
	s.startRecipe("framework", "Set up a Framework laptop")
	s.waitFor("hostnamectl")
	s.keys("Enter")
	s.waitFor("? Which Framework model is this?", "Hardware Model: Laptop 13", "Answer  13")
	s.keys("Enter")
	s.waitFor(`sudo apt-get install -y "$package"`, "with package=fwupd")
	s.keys("Enter")
	s.waitFor("with package=power-profiles-daemon")
	s.close()
	e.restart()
	os.WriteFile(filepath.Join(e.root, "recipes", "framework.star"), []byte("broken("), 0o600)

	resumed := e.open(shells[len(shells)-1])
	resumed.openOverlay()
	resumed.waitFor("↻ Set up a Framework laptop", "saved · resume where it stopped", "recipe changed since it started")
	resumed.keys("Enter")
	resumed.waitFor("with package=power-profiles-daemon")
	resumed.keys("Enter")
	resumed.waitFor("with package=fprintd")
	resumed.keys("Enter")
	resumed.waitFor("Restart now.", "systemctl reboot")
	resumed.keys("Enter")
	resumed.waitFor("fprintd-enroll", "NEXT STEP")
	resumed.keys("Enter")
	resumed.waitFor("Place your right index finger")
	resumed.keys("Enter")
	resumed.waitFor("✓ Finished")
	resumed.keys("Enter")
	resumed.waitGone("✓ Finished")

	calls := e.calls()
	for call, want := range map[string]int{"hostnamectl": 1, "apt-get install -y fwupd": 1, "apt-get install -y power-profiles-daemon": 1, "systemctl reboot": 1} {
		if got := strings.Count(calls, call); got != want {
			t.Fatalf("%q ran %d times, want %d:\n%s", call, got, want, calls)
		}
	}
	if runs, _ := os.ReadDir(filepath.Join(e.root, "state", "trod", "runs")); len(runs) != 0 {
		t.Fatalf("finished run is still saved")
	}
}

func TestOneTerminalAtATime(t *testing.T) {
	e := newEnv(t)
	first := e.open("bash")
	first.startRecipe("slow", "Wait for a slow command")
	first.waitFor("NEXT STEP")

	second := e.open(availableShells(t)[len(availableShells(t))-1])
	second.openOverlay()
	second.waitFor("↻ Wait for a slow command", "open in another terminal")
	second.keys("Enter")
	second.waitFor("this run is open in another terminal")
	second.keys("Escape")
	second.waitGone("◆ trod")

	first.keys("Escape")
	first.waitGone("NEXT STEP")
	second.openOverlay()
	second.waitFor("next: sleep 30")
	second.keys("Enter")
	second.waitFor("NEXT STEP")
}

func TestKriaWarnsBeforeReplacingAProfile(t *testing.T) {
	e := newEnv(t)
	os.WriteFile(filepath.Join(e.root, "fake", "active-enp1s0"), []byte("Wired connection 1\n"), 0o600)
	s := e.open("bash")
	s.startRecipe("connect kria", "Connect to a Kria board")
	s.waitFor("NEXT STEP")
	s.keys("Enter")
	s.waitFor("Answer  wlp2s0")
	s.keys("Down")
	s.waitFor("Answer  enp1s0")
	s.keys("Enter")
	s.waitForWrapped(`enp1s0 is used by "Wired connection 1". The next step replaces it with a shared connection.`,
		"nmcli connection add type ethernet")
}

func TestRecipeFeatures(t *testing.T) {
	e := newEnv(t)
	s := e.open("bash")
	s.startRecipe("branch", "Branch on an answer")
	s.waitFor("? Pick a color", "Answer  red")
	s.keys("Right")
	s.waitFor("Answer  green")
	s.keys("Enter")
	s.waitFor(`echo "chose green"`, "NEXT STEP")
	s.keys("Enter")
	s.waitFor(`echo "loop $n of $color"`, "with color=green n=1")
	s.keys("Enter")
	s.waitFor("with color=green n=2")
	s.keys("Enter")
	s.waitFor(`echo "done from another recipe"`, "NEXT STEP")
	s.keys("Enter")
	s.waitFor("? Shouted GREEN!")
	s.text("ok")
	s.keys("Enter")
	s.waitFor("✓ Finished")
	s.keys("Enter")
	s.waitGone("✓ Finished")
	scrollback := s.scrollback()
	for _, want := range []string{"\nchose green", "\nloop 1 of green", "\nloop 2 of green", "\ndone from another recipe"} {
		if !strings.Contains(scrollback, want) {
			t.Fatalf("missing %q in:\n%s", want, scrollback)
		}
	}
	if strings.Contains(scrollback, "\nchose red") || strings.Contains(scrollback, "\nchose something else") {
		t.Fatalf("ran the wrong branch:\n%s", scrollback)
	}
}

// TestTrodCalledInAStep refuses to open trod from a step, and keeps the
// run going.
func TestTrodCalledInAStep(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newEnv(t)
			s := e.open(shell)
			s.startRecipe("call trod", "Call trod in a step")
			s.waitFor("NEXT STEP", "trod say done")
			s.keys("Enter")
			s.waitFor("FAILED with status 1")
			s.keys("C-s")
			s.waitFor("? Called?")
			s.keys("Escape")
			s.waitGone("? Called?")
			if !strings.Contains(s.screen(), "trod: a recipe is already running a step in this terminal") {
				t.Fatalf("the step does not say why trod did not open:\n%s", s.screen())
			}
		})
	}
}

func TestRecipeProblems(t *testing.T) {
	e := newEnv(t)
	os.WriteFile(filepath.Join(e.root, "recipes", "broken.recipe"), []byte("@recipe x \"X\"\n@if True\nls\n"), 0o600)
	s := e.open("bash")
	s.openOverlay()
	s.waitFor("broken.recipe:2: @if is missing its @end")
	s.keys("Escape")
	s.waitGone("◆ trod")

	s.startRecipe("carry on", "Carry on after a failure")
	s.waitFor("NEXT STEP")
	s.keys("Enter")
	s.waitFor("FAILED with status 1")
	s.keys("C-s")
	s.waitFor("? Carried on?")
	s.keys("C-x")
	s.waitFor("press ctrl-x again")
	s.text("y")
	s.waitGone("press ctrl-x again")
	s.keys("C-x")
	s.waitFor("press ctrl-x again")
	s.keys("C-x")
	s.waitGone("? Carried on?")

	s.startRecipe("stop with", "Stop with an error")
	s.waitFor("The recipe stopped with an error", "something is off", "flow.recipe:")
	s.keys("Enter")
	s.waitGone("something is off")

	s.startRecipe("only for fish", "Only for fish")
	s.waitFor("Only for fish needs fish")
	s.keys("C-u")
	s.waitFor("Set up a Framework laptop")
	if strings.Contains(s.screen(), "↻") {
		t.Fatalf("stopped or failed runs are still listed:\n%s", s.screen())
	}
}

func TestSkipAStep(t *testing.T) {
	e := newEnv(t)
	s := e.open("bash")
	s.startRecipe("say done", "Say done")
	s.waitFor("NEXT STEP", "^S  skip")
	s.keys("C-s")
	s.waitFor("✓ Finished", `↷ echo "done from another recipe"`)
	s.keys("Enter")
	s.waitGone("✓ Finished")
	if strings.Contains(s.screen(), "done from another recipe") {
		t.Fatalf("the skipped step ran:\n%s", s.screen())
	}
}

// TestGoBack goes back from a question to the step it reads, and from a step
// to the one skipped before it.
func TestGoBack(t *testing.T) {
	e := newEnv(t)
	s := e.open("bash")
	s.startRecipe("connect kria", "Connect to a Kria board")
	s.waitFor("NEXT STEP", "nmcli device status")
	s.keys("Enter")
	s.waitFor("? Which Ethernet port connects to the Kria?", "^B  previous step")
	s.keys("C-b")
	s.waitFor("NEXT STEP", "$ nmcli device status")
	s.keys("Enter")
	s.waitFor("? Which Ethernet port connects to the Kria?", "Answer  wlp2s0")
	s.keys("Down", "Down")
	s.waitFor("Answer  enx00e04c680001")
	s.keys("Enter")
	s.waitFor("NEXT STEP", "nmcli connection add type ethernet")
	s.keys("C-s")
	s.waitFor("↷ nmcli connection add", `nmcli connection up "$profile"`)
	s.keys("C-b")
	s.waitFor("NEXT STEP", "nmcli connection add type ethernet", "→ enx00e04c680001")
	s.keys("Enter")
	s.waitFor(`nmcli connection up "$profile"`)
	if n := strings.Count(e.calls(), "connection add"); n != 1 {
		t.Fatalf("nmcli connection add ran %d times:\n%s", n, e.calls())
	}
	if n := strings.Count(e.calls(), "device status"); n != 2 {
		t.Fatalf("nmcli device status ran %d times, the replay should not run it:\n%s", n, e.calls())
	}
}

// TestGoBackFromARepeatedStep goes back from a step run again and from a
// question shown again: both times to the step before, not to the same one.
func TestGoBackFromARepeatedStep(t *testing.T) {
	e := newEnv(t)
	s := e.open("bash")
	s.startRecipe("failing step again", "Run a failing step again")
	s.waitFor("NEXT STEP", "$ echo before")
	s.keys("Enter")
	s.waitFor("NEXT STEP", "$ false")
	s.keys("Enter")
	s.waitFor("FAILED with status 1")
	s.keys("Enter")
	s.waitGone("FAILED with status 1")
	s.waitFor("NEXT STEP", "$ false")
	s.keys("C-b")
	s.waitFor("NEXT STEP", "$ echo before")
	s.keys("Escape")
	s.waitGone("NEXT STEP")

	e.setNeighbours("10.42.0.5 lladdr 00:0a:35:00:00:05 FAILED\n")
	pickInterface(s)
	s.waitFor("10.42.0.5 lladdr 00:0a:35:00:00:05 FAILED")
	e.setNeighbours("10.42.0.23 lladdr 00:0a:35:00:22:01 REACHABLE\n")
	s.keys("C-r")
	s.waitFor("10.42.0.23 lladdr 00:0a:35:00:22:01 REACHABLE")
	s.keys("C-b")
	s.waitFor("NEXT STEP", `ip neigh show dev "$iface"`)
}

// TestGoBackIntoAFinishedPhase goes back from the first step of a phase to
// the question that ended the phase before it.
func TestGoBackIntoAFinishedPhase(t *testing.T) {
	e := newEnv(t)
	s := e.open("bash")
	s.startRecipe("framework", "Set up a Framework laptop")
	s.waitFor("hostnamectl")
	s.keys("Enter")
	s.waitFor("? Which Framework model is this?", "Answer  13")
	s.keys("Enter")
	s.waitFor(`sudo apt-get install -y "$package"`, "with package=fwupd")
	s.keys("C-b")
	s.waitFor("? Which Framework model is this?", "Answer  13")
	if strings.Contains(s.screen(), "stopped replaying") {
		t.Fatalf("going back into a finished phase took another path:\n%s", s.screen())
	}
	s.keys("Enter")
	s.waitFor(`sudo apt-get install -y "$package"`, "with package=fwupd")
	if n := strings.Count(e.calls(), "hostnamectl"); n != 1 {
		t.Fatalf("hostnamectl ran %d times, the replay should not run it:\n%s", n, e.calls())
	}
}

// TestGoBackWhenThePhaseCannotBeSaved leaves the run where it was, and
// usable, when going back fails.
func TestGoBackWhenThePhaseCannotBeSaved(t *testing.T) {
	e := newEnv(t)
	s := e.open("bash")
	s.startRecipe("framework", "Set up a Framework laptop")
	s.waitFor("hostnamectl")
	s.keys("Enter")
	s.waitFor("? Which Framework model is this?", "Answer  13")
	s.keys("Enter")
	s.waitFor(`sudo apt-get install -y "$package"`, "with package=fwupd")
	saved, _ := filepath.Glob(filepath.Join(e.root, "state", "trod", "runs", "*"))
	if len(saved) != 1 {
		t.Fatalf("expected one saved run, got %v", saved)
	}
	os.Chmod(saved[0], 0o500)
	s.keys("C-b")
	s.waitForWrapped("cannot save phase", `sudo apt-get install -y "$package"`)
	os.Chmod(saved[0], 0o700)
	s.keys("C-b")
	s.waitFor("? Which Framework model is this?", "Answer  13")
}

// TestGoBackOnAnotherPath changes what the recipe's path depends on, then
// goes back: trod must say it stopped replaying instead of feeding the new
// path old results.
func TestGoBackOnAnotherPath(t *testing.T) {
	e := newEnv(t)
	s := e.open("bash")
	s.startRecipe("another path", "Take another path when going back")
	for _, command := range []string{"$ echo first", "$ echo without sources", "$ echo last"} {
		s.waitFor("NEXT STEP", command)
		s.keys("Enter")
	}
	s.waitFor("NEXT STEP", "$ echo end")
	settings := filepath.Join(e.root, "home", ".config", "trod", "config.toml")
	os.MkdirAll(filepath.Dir(settings), 0o700)
	os.WriteFile(settings, []byte("[[sources]]\nname = \"team\"\nurl = \"https://example.com/runbooks\"\n"), 0o600)
	s.keys("C-b")
	s.waitFor("NEXT STEP", "$ echo with sources", "trod stopped replaying here")
}

func TestQuestionKeys(t *testing.T) {
	e := newEnv(t)
	s := e.open("bash")
	s.startRecipe("long list", "Pick from a long list")
	s.waitFor("NEXT STEP")
	s.keys("Enter")
	s.waitFor("? Which item?", "Answer  item-1")
	if lines := strings.Count(s.screen(), "\n"); lines > 40 {
		t.Fatalf("tray taller than the terminal")
	}
	s.keys("End")
	s.waitFor("Answer  item-200", "│ item-200")
	s.keys("PageUp")
	s.waitFor("Answer  item-190", "│ item-190")
	s.keys("Home")
	s.waitFor("Answer  item-1", "│ item-1\n")
	s.keys("S-Left")
	s.waitFor("Answer  item-\n")
	s.keys("S-Right")
	s.waitFor("Answer  item-1\n")

	s.text("two words")
	s.keys("Enter")
	s.waitFor(`"two words" is not a single word`)
	s.keys("Escape")
	s.waitFor("Answer  item-1\n")

	s.tmux("set-buffer", "item-77\nitem-78\n")
	s.tmux("paste-buffer", "-p")
	s.waitFor("Answer  item-77\n")
	s.keys("Enter")
	s.waitFor("? Picked item-77")
}

// TestClickDisarmsStop asks again before stopping the run a click chose
// after ctrl-x warned about another one.
func TestClickDisarmsStop(t *testing.T) {
	e := newEnv(t)
	s := e.open("bash")
	s.startRecipe("slow", "Wait for a slow command")
	s.waitFor("NEXT STEP")
	s.keys("Escape")
	s.waitGone("NEXT STEP")
	s.startRecipe("carry on", "Carry on after a failure")
	s.waitFor("NEXT STEP")
	s.keys("Escape")
	s.waitGone("NEXT STEP")
	s.openOverlay()
	s.waitFor("▸ ↻ Carry on after a failure", "↻ Wait for a slow command")
	s.keys("C-x")
	s.waitFor("press ctrl-x again")
	s.click("Wait for a slow command", 1)
	s.waitFor("▸ ↻ Wait for a slow command")
	s.waitGone("press ctrl-x again")
	s.keys("C-x")
	s.waitFor("press ctrl-x again", "↻ Wait for a slow command", "↻ Carry on after a failure")
}

func TestPickQuotedPathWithSpaces(t *testing.T) {
	e := newEnv(t)
	s := e.open("bash")
	s.startRecipe("file path", "Pick a file path")
	s.waitFor("NEXT STEP")
	s.keys("Enter")
	s.waitFor("? Which file?", "expects a file path", "Answer  /tmp/My Files/a b.txt\n")
	s.keys("Enter")
	s.waitFor("NEXT STEP")
	s.keys("Enter")
	s.waitFor("✓ Finished")
	s.keys("Enter")
	s.waitFor("\npicked [/tmp/My Files/a b.txt]")
}

func TestMouse(t *testing.T) {
	e := newEnv(t)
	s := e.open("bash")
	s.openOverlay()
	s.text("kria")
	s.waitFor("▸ Connect to a Kria board")
	s.keys("BSpace", "BSpace", "BSpace", "BSpace")
	s.waitFor("type to filter")
	s.click("Connect to a Kria board", 1)
	s.waitFor("▸ Connect to a Kria board")
	s.click("Say done", 2)
	s.waitFor("NEXT STEP", `echo "done from another recipe"`)
	s.click(" esc ", 1)
	s.waitGone("NEXT STEP")

	s.startRecipe("connect kria", "Connect to a Kria board")
	s.waitFor("NEXT STEP", "nmcli device status")
	s.click(" enter ", 1)
	s.waitFor("? Which Ethernet port connects to the Kria?", "Answer  wlp2s0")
	s.click("enx00e04c680001", 1)
	s.waitFor("Answer  enx00e04c680001")
	s.click("Which Ethernet port", 2)
	s.waitFor("? Which Ethernet port connects to the Kria?", "Answer  enx00e04c680001")
	s.click("enx00e04c680001", 2)
	s.waitFor("nmcli connection add type ethernet", "profile=shared-enx00e04c680001")
}

// TestTerminalRestoredAfterACrash kills the tray, as a crash would. The
// shell must bring its screen back and turn mouse reports off, or clicks
// would type junk at the prompt.
func TestTerminalRestoredAfterACrash(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newEnv(t)
			s := e.open(shell)
			s.openOverlay()
			if flag := strings.TrimSpace(s.tmux("display-message", "-p", "#{mouse_button_flag}")); flag != "1" {
				t.Fatalf("the tray does not report the mouse: %q", flag)
			}
			exec.Command("pkill", "-KILL", "-f", filepath.Join(binDir, "trod")+" ui").Run()
			s.waitGone("◆ trod")
			if flag := strings.TrimSpace(s.tmux("display-message", "-p", "#{mouse_button_flag}")); flag != "0" {
				t.Fatalf("the terminal still reports the mouse after the tray died")
			}
		})
	}
}

func TestClickKeepsTheOutputStill(t *testing.T) {
	e := newEnv(t)
	s := e.open("bash")
	s.startRecipe("long list", "Pick from a long list")
	s.waitFor("NEXT STEP")
	s.keys("Enter")
	s.waitFor("? Which item?", "Answer  item-1")
	s.keys("End")
	s.waitFor("Answer  item-200")
	_, before := s.find("│ item-185")
	s.click("item-185", 1)
	s.waitFor("Answer  item-185")
	if _, after := s.find("│ item-185"); after != before {
		t.Fatalf("the output scrolled from row %d to %d", before, after)
	}
}

func TestDragToSelect(t *testing.T) {
	e := newEnv(t)
	s := e.open("bash")
	s.startRecipe("connect kria", "Connect to a Kria board")
	s.waitFor("NEXT STEP", "nmcli device status")
	s.keys("Enter")
	s.waitFor("? Which Ethernet port connects to the Kria?", "Answer  wlp2s0")
	s.drag("ethernet  disconnected")
	s.waitFor("Answer  ethernet  disconnected\n")
	s.drag("enx00e04c68")
	s.waitFor("Answer  enx00e04c68\n")
	s.keys("S-Right", "S-Right")
	s.waitFor("Answer  enx00e04c6800\n")

	x, y := s.find("disconnected  --")
	end := x + len("disconnected") - 1
	s.mouse(fmt.Sprintf("\x1b[<0;%d;%dM\x1b[<32;%d;%dM\x1b[<32;%d;%dM\x1b[<0;%d;%dm", end, y, end-1, y, x, y, x, y))
	s.waitFor("Answer  disconnected\n")
	s.keys("Right")
	s.waitFor("Answer  --\n")
	s.keys("Left", "Left")
	s.waitFor("Answer  ethernet\n")
	s.keys("Left")
	s.waitFor("Answer  enx00e04c680001\n")
	s.keys("Enter")
	s.waitFor("nmcli connection add type ethernet", "profile=shared-enx00e04c680001")
}

func TestNarrowAndResizedTerminal(t *testing.T) {
	e := newEnv(t)
	s := e.open("bash")
	s.tmux("resize-window", "-x", "30")
	s.startRecipe("kria", "Connect to a Kria board")
	s.waitFor("NEXT STEP")
	checkWidth := func(width int) {
		for _, row := range strings.Split(s.screen(), "\n") {
			if n := len([]rune(row)); n > width {
				t.Fatalf("row wider than %d: %q\n%s", width, row, s.screen())
			}
		}
	}
	checkWidth(30)
	s.tmux("resize-window", "-x", "100")
	time.Sleep(200 * time.Millisecond)
	s.tmux("resize-window", "-x", "50")
	time.Sleep(200 * time.Millisecond)
	s.waitFor("NEXT STEP")
	checkWidth(50)
	if strings.Count(s.screen(), "◆ trod  Connect to a Kria") != 1 {
		t.Fatalf("resizing left a stale tray behind:\n%s", s.screen())
	}
	s.keys("Escape")
	s.waitGone("NEXT STEP")
	if strings.Contains(s.screen(), "◆ trod") {
		t.Fatalf("tray left behind after closing:\n%s", s.screen())
	}
}

func TestViMode(t *testing.T) {
	setups := map[string]string{"bash": "set -o vi", "zsh": "bindkey -v", "fish": "fish_vi_key_bindings"}
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newEnv(t)
			s := e.openWith(shell, setups[shell])
			s.text("echo vi")
			s.keys("C-g")
			s.waitFor("◆ trod")
			s.keys("Escape")
			s.waitFor("echo vi")
		})
	}
}

func TestBashHistoryKeepsTypedCommands(t *testing.T) {
	for _, histcontrol := range []string{"", "ignorespace"} {
		t.Run("HISTCONTROL="+histcontrol, func(t *testing.T) {
			e := newEnv(t)
			s := e.openWith("bash", "HISTCONTROL="+histcontrol)
			s.text("trod")
			s.keys("Enter")
			s.waitFor("◆ trod")
			s.keys("Escape")
			s.waitGone("◆ trod")
			s.keys("C-g")
			s.waitFor("◆ trod")
			s.keys("Escape")
			s.waitGone("◆ trod")
			screen := s.run("history | grep -c 'tro[d]$' | sed 's/^/hi''ts:/'", "hits:")
			if !strings.Contains(screen, "hits:1") {
				t.Fatalf("want exactly the typed trod in history:\n%s", screen)
			}
		})
	}
}

func TestShellLimitedRecipeRunsInItsShell(t *testing.T) {
	if _, err := exec.LookPath("fish"); err != nil {
		t.Skip("fish is not installed")
	}
	e := newEnv(t)
	s := e.open("fish")
	s.startRecipe("only for fish", "Only for fish")
	s.waitFor(`echo "fish only"`, "NEXT STEP")
	s.keys("Enter")
	s.waitFor("✓ Finished")
}

func TestDaemonFromAnotherBinary(t *testing.T) {
	e := newEnv(t)
	s := e.open("bash")
	daemonPID := func() string {
		data, _ := os.ReadFile(filepath.Join(e.root, "run", "trod", "daemon.pid"))
		return string(data)
	}
	s.openOverlay()
	s.keys("Escape")
	s.waitGone("◆ trod")
	first := daemonPID()
	s.run(`mkdir -p ~/other && cp "$(type -P trod)" ~/other/ && eval "$(~/other/trod init bash)" && echo swi''tched`, "\nswitched")

	s.startRecipe("slow", "Wait for a slow command")
	s.waitFor("NEXT STEP")
	second := daemonPID()
	if first == second {
		t.Fatalf("an idle daemon from another binary was kept")
	}
	s.keys("Escape")
	s.waitGone("NEXT STEP")

	s.run(`eval "$(command trod init bash)" && echo ba''ck`, "\nback")
	s.openOverlay()
	s.waitFor("↻ Wait for a slow command")
	if daemonPID() != second {
		t.Fatalf("a daemon holding a run was replaced")
	}
}

func TestOldShellSetupIsToldToReload(t *testing.T) {
	cmd := exec.Command(filepath.Join(binDir, "trod"), "ui", "--adapter", "1", "--shell", "bash", "--pid", "1", "--channel", t.TempDir())
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState.ExitCode() != exitProblem || !strings.Contains(string(out), "open a new terminal, or run: exec $SHELL") {
		t.Fatalf("got %v: %s", err, out)
	}
}

func TestStrictShellOptions(t *testing.T) {
	setups := map[string]string{
		"bash": "set -u\ntrap 'echo my-err-trap' ERR",
		"zsh":  "setopt ERR_RETURN NO_UNSET KSH_ARRAYS",
	}
	for _, shell := range availableShells(t) {
		if setups[shell] == "" {
			continue
		}
		t.Run(shell, func(t *testing.T) {
			e := newEnv(t)
			s := e.openWith(shell, setups[shell])
			s.text("echo kept")
			s.startRecipe("carry on", "Carry on after a failure")
			s.waitFor("NEXT STEP")
			s.keys("Enter")
			s.waitFor("FAILED with status 1")
			s.keys("C-s")
			s.waitFor("? Carried on?")
			s.text("yes")
			s.keys("Enter")
			s.waitFor("✓ Finished")
			s.keys("Enter")
			s.waitFor(s.prompt + "echo kept")
			s.keys("C-u")
			if shell == "bash" {
				s.run("trap -p ERR | sed 's/^/tr''ap:/'", "trap:trap -- 'echo my-err-trap' ERR")
			}
		})
	}
}

func TestQuietChecks(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newEnv(t)
			s := e.open(shell)
			if shell == "fish" {
				s.run("set -g PROBE_VALUE 'a b'; echo se''t", "\nset")
			} else {
				s.run("PROBE_VALUE='a b'; echo se''t", "\nset")
			}
			s.startRecipe("quiet reads", "Look at the shell quietly")
			s.waitFor("got=[a b] missing=None status=3 out=[partial]")
			if left, _ := filepath.Glob(filepath.Join(e.root, "run", "trod-channel.*", "*-*")); len(left) > 0 {
				t.Fatalf("outputs already read are still on disk: %v", left)
			}
			s.keys("Escape")
			s.waitGone("got=[")
			s.run("pwd | sed 's/^/whe''re:/'", "where:"+filepath.Join(e.root, "work"))
			if shell == "fish" {
				s.run("set -q __tr_status; and echo left''over; or echo cl''ean", "\nclean")
			}
		})
	}
}

func TestSlowQuietCheck(t *testing.T) {
	e := newEnv(t)
	s := e.open("bash")
	s.startRecipe("at length", "Check at length")
	s.waitFor("? Ready?")
	s.text("yes")
	s.keys("Enter")
	s.waitFor("Working…")
	time.Sleep(time.Second)
	if screen := s.screen(); strings.Contains(screen, "back to shell") || strings.Contains(screen, "previous step") || !strings.Contains(screen, "Working…") {
		t.Fatalf("the tray offers keys while the shell runs the check:\n%s", screen)
	}
	s.waitFor("? Checked")
}

// TestInterruptedQuietCheck presses ctrl-c while the shell runs a quiet
// check for a recipe opened with the key, then twice in a row: the run
// carries on, and each check it stopped reports status 130.
func TestInterruptedQuietCheck(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newEnv(t)
			s := e.open(shell)
			s.text("echo typed")
			s.startRecipe("at length", "Check at length")
			s.waitFor("? Ready?")
			s.text("yes")
			s.keys("Enter")
			s.waitFor("Working…")
			time.Sleep(500 * time.Millisecond)
			s.keys("C-c")
			s.waitFor("? Checked")
			s.text("yes")
			s.keys("Enter")
			s.waitFor("NEXT STEP", "after the check")
			s.keys("Enter")
			s.waitFor("✓ Finished")
			s.keys("Enter")
			s.waitGone("✓ Finished")
			s.waitFor(s.prompt + "echo typed")
			s.keys("C-u")
			s.run("echo pro''mpt works", "prompt works")

			s.startRecipe("three times", "Check three times")
			for _, check := range []string{"second", "third"} {
				s.waitForFile(filepath.Join(e.root, "work", check))
				s.keys("C-c")
			}
			s.waitFor("? first=0 second=130 third=130")
			s.text("yes")
			s.keys("Enter")
			s.waitFor("✓ Finished")
			s.keys("Enter")
			s.waitGone("✓ Finished")
			if scrollback := s.scrollback(); strings.Contains(scrollback, "unknown option") {
				t.Fatalf("the adapter printed an error:\n%s", scrollback)
			}
			s.run("echo st''ill works", "still works")
			if left, _ := filepath.Glob(filepath.Join(e.root, "run", "trod-channel.*")); len(left) > 0 {
				t.Fatalf("channels are left behind: %v", left)
			}
		})
	}
}

func TestOddOutput(t *testing.T) {
	e := newEnv(t)
	s := e.open("bash")
	s.startRecipe("odd output", "Pick from odd output")
	s.waitFor("NEXT STEP")
	s.keys("Enter")
	began := time.Now()
	s.waitFor("? Which interface?", "Answer  eth0\n", "│ eth0 up", "│ wlan0 down")
	if waited := time.Since(began); waited > 2*time.Second {
		t.Fatalf("a background job held the question back for %v", waited)
	}
	s.keys("Enter")
	s.waitFor("echo second-output", "NEXT STEP")
	s.keys("Enter")
	s.waitFor("? Seen the second output?", "│ second-output")
	s.text("yes")
	s.keys("Enter")
	s.waitFor("NEXT STEP", `test -n "$title"`)
	s.keys("Enter")
	s.waitFor("✓ Finished")
	if title := s.tmux("display-message", "-p", "#{pane_title}"); strings.Contains(title, "from a value") {
		t.Fatalf("a value in a step's header set the terminal title to %q", title)
	}
}

func TestVersionAndHelp(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			s := newEnv(t).open(shell)
			s.run("trod version", "\ntrod "+version)
			s.run("trod -h", "Recipes are read from $TROD_PATH")
		})
	}
}

func TestTrayLeavesTheScreenAsItWas(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newEnv(t)
			s := e.open(shell)
			s.run("seq 1 5 | sed 's/^/li''ne /'", "line 5")
			s.text("echo half typed")
			s.keys("Left", "Left", "Left")
			cursor := func() string { return s.tmux("display-message", "-p", "#{cursor_x},#{cursor_y}") }
			before, at := s.screen(), cursor()

			s.openOverlay()
			s.text("kria")
			s.keys("Escape")
			s.waitGone("◆ trod")
			if after := s.screen(); after != before || cursor() != at {
				t.Fatalf("the screen changed:\nbefore (cursor %s):\n%s\nafter (cursor %s):\n%s", at, before, cursor(), after)
			}

			s.startRecipe("quiet reads", "Look at the shell quietly")
			s.waitFor("? got=[")
			s.keys("Escape")
			s.waitGone("◆ trod")
			if after := s.screen(); after != before || cursor() != at {
				t.Fatalf("quiet steps changed the screen:\n%s", after)
			}
		})
	}
}

func TestTrayShowsThePaneUnderneathInTmux(t *testing.T) {
	e := newEnv(t)
	e.insideTmux = true
	s := e.open("bash")
	s.run("seq 1 40 | sed 's/^/pa''ne line /'", "pane line 40")
	s.openOverlay()
	s.waitFor("pane line 40")
	s.keys("Escape")
	s.waitGone("◆ trod")

	plain := newEnv(t)
	other := plain.open("bash")
	other.run("seq 1 40 | sed 's/^/pa''ne line /'", "pane line 40")
	other.openOverlay()
	if strings.Contains(other.screen(), "pane line 40") {
		t.Fatalf("outside tmux the tray cannot know what it covers:\n%s", other.screen())
	}
}

func TestDefaultUbuntuTerminalSize(t *testing.T) {
	e := newEnv(t)
	e.width, e.height = 80, 24
	e.setNeighbours("10.42.0.17 lladdr 3c:52:82:11:aa:02 STALE\n")
	s := e.open("bash")
	pickInterface(s)
	screen := s.waitFor("│ 10.42.0.17 lladdr 3c:52:82:11:aa:02 STALE", "Answer  10.42.0.17", "back to shell")
	for _, row := range strings.Split(screen, "\n") {
		if n := len([]rune(row)); n > 80 {
			t.Fatalf("row wider than the terminal: %q", row)
		}
	}
}
