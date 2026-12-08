package main

import (
	"debug/elf"
	"debug/macho"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestInstallFromAFolder installs trod from a folder the way it comes on a
// USB key, then upgrades it twice: once with the old daemon idle, once with
// a run open in it.
func TestInstallFromAFolder(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newEnv(t)
			home := filepath.Join(e.root, "home")
			fakes, _ := filepath.Abs("testdata/fakes")
			e.setVar("PATH", fakes+":"+systemPath())
			e.removeVar("TROD_PATH")
			startupFile := writeStartupFile(t, home, shell)

			usb := filepath.Join(e.root, "usb")
			copyFile(t, filepath.Join(binDir, "trod"), filepath.Join(usb, "trod"))
			for _, from := range []string{"recipes", "testdata/recipes"} {
				entries, _ := os.ReadDir(from)
				for _, entry := range entries {
					copyFile(t, filepath.Join(from, entry.Name()), filepath.Join(usb, "recipes", entry.Name()))
				}
			}

			copyFile(t, filepath.Join(usb, "recipes", "kria.recipe"), filepath.Join(usb, "recipes", ".git", "HEAD"))
			copyFile(t, filepath.Join(usb, "recipes", "kria.recipe"), filepath.Join(usb, "recipes", ".installed"))

			installed := filepath.Join(home, ".local", "bin", "trod")
			out := e.install(usb, shell)
			expectOutput(t, out, "Installed "+installed, "Set up "+shell+" in "+startupFile, "Copied 16 recipe files")

			s := e.openInstalled(shell)
			s.startRecipe("say done", "Say done")
			s.waitFor("NEXT STEP")
			s.keys("Enter")
			s.waitFor("✓ Finished")
			s.keys("Enter")
			s.waitGone("✓ Finished")
			s.waitFor("done from another recipe")
			firstDaemon := e.daemonPID()

			recipes := filepath.Join(home, ".config", "trod", "recipes")
			if _, err := os.Stat(filepath.Join(recipes, ".git")); err == nil {
				t.Fatalf("a hidden folder was copied with the recipes")
			}
			appendTo(t, filepath.Join(usb, "trod"), "\x00newer")
			appendTo(t, filepath.Join(usb, "recipes", "slow.recipe"), "# newer\n")
			appendTo(t, filepath.Join(usb, "recipes", "kria.recipe"), "# newer\n")
			appendTo(t, filepath.Join(recipes, "kria.recipe"), "# mine\n")
			appendTo(t, filepath.Join(recipes, "flow.recipe"), "# mine\n")
			copyFile(t, filepath.Join(recipes, "flow.recipe"), filepath.Join(recipes, "flow.recipe.new"))
			out = e.install(usb, shell)
			expectOutput(t, out, "Copied 1 recipe files", "Kept your edited kria.recipe")
			if strings.Contains(out, "flow.recipe") {
				t.Fatalf("install speaks of flow.recipe, which has no new version:\n%s", out)
			}
			if _, err := os.Stat(filepath.Join(recipes, "flow.recipe.new")); err == nil {
				t.Fatalf("there is a flow.recipe.new, though flow.recipe has no new version")
			}
			if !strings.HasSuffix(readFile(t, filepath.Join(recipes, "flow.recipe")), "# mine\n") {
				t.Fatalf("the edited flow.recipe was overwritten")
			}
			if !strings.HasSuffix(readFile(t, filepath.Join(recipes, "slow.recipe")), "# newer\n") {
				t.Fatalf("slow.recipe was not updated")
			}
			if !strings.HasSuffix(readFile(t, filepath.Join(recipes, "kria.recipe")), "# mine\n") {
				t.Fatalf("the edited kria.recipe was overwritten")
			}
			expectOutput(t, out, "the new version is in "+filepath.Join(recipes, "kria.recipe.new"))
			if readFile(t, filepath.Join(recipes, "kria.recipe.new")) != readFile(t, filepath.Join(usb, "recipes", "kria.recipe")) {
				t.Fatalf("kria.recipe.new is not the new version")
			}
			if n := strings.Count(readFile(t, startupFile), blockStart); n != 1 {
				t.Fatalf("%s loads trod %d times:\n%s", startupFile, n, readFile(t, startupFile))
			}

			s.startRecipe("slow", "Wait for a slow command")
			s.waitFor("NEXT STEP")
			if !processEnds(firstDaemon) {
				t.Fatalf("the idle daemon from the old binary is still running")
			}
			s.keys("Escape")
			s.waitGone("NEXT STEP")
			busyDaemon := e.daemonPID()
			appendTo(t, filepath.Join(usb, "trod"), "\x00newest")
			out = e.install(usb, shell)
			expectOutput(t, out, "Kept your edited kria.recipe")
			if strings.Contains(out, "up to date") {
				t.Fatalf("install says the recipes are up to date, though it kept an edited one:\n%s", out)
			}
			if e.daemonPID() != busyDaemon {
				t.Fatalf("a daemon holding a run was stopped")
			}

			fresh := e.openInstalled(shell)
			fresh.openOverlay()
			fresh.waitFor("↻ Wait for a slow command")

			copyFile(t, filepath.Join(usb, "recipes", "kria.recipe"), filepath.Join(recipes, "kria.recipe"))
			e.install(usb, shell)
			if _, err := os.Stat(filepath.Join(recipes, "kria.recipe.new")); err == nil {
				t.Fatalf("kria.recipe.new is still there, though kria.recipe is the new version")
			}
		})
	}
}

// TestInstallKeepsTheStartupFile installs into a .bashrc that links to
// another file, then into one whose trod block lost its end line.
func TestInstallKeepsTheStartupFile(t *testing.T) {
	e := newEnv(t)
	home := filepath.Join(e.root, "home")
	dotfile := filepath.Join(home, "dotfiles", "bashrc")
	os.MkdirAll(filepath.Dir(dotfile), 0o700)
	os.WriteFile(dotfile, []byte("PS1='$ '\n"), 0o600)
	os.Symlink(dotfile, filepath.Join(home, ".bashrc"))
	e.install(binDir, "bash")
	if target, err := os.Readlink(filepath.Join(home, ".bashrc")); err != nil || target != dotfile {
		t.Fatalf(".bashrc no longer links to %s: %q, %v", dotfile, target, err)
	}
	if !strings.Contains(readFile(t, dotfile), blockEnd) {
		t.Fatalf("trod was not added to %s:\n%s", dotfile, readFile(t, dotfile))
	}

	broken := blockStart + "\neval \"$(trod init bash)\"\nalias ll='ls -l'\n"
	os.WriteFile(dotfile, []byte(broken), 0o600)
	cmd := exec.Command(filepath.Join(binDir, "trod"), "install", "bash")
	cmd.Env = e.vars
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "has no") {
		t.Fatalf("install accepted a trod block without its end line: %v\n%s", err, out)
	}
	if readFile(t, dotfile) != broken {
		t.Fatalf("install changed %s:\n%s", dotfile, readFile(t, dotfile))
	}
}

// TestInstallNeedsAShell says how to name the shell when $SHELL does not.
func TestInstallNeedsAShell(t *testing.T) {
	e := newEnv(t)
	cmd := exec.Command(filepath.Join(binDir, "trod"), "install", "--to", filepath.Join(e.root, "bin"))
	cmd.Env = append(append([]string{}, e.vars...), "SHELL=/bin/sh")
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "| sh -s bash") {
		t.Fatalf("install does not say how to name the shell: %v\n%s", err, out)
	}
}

// TestInstallAgainKeepsTheShells sets up the shells named, then upgrades
// without naming any: the same shells are set up, whatever $SHELL says.
func TestInstallAgainKeepsTheShells(t *testing.T) {
	e := newEnv(t)
	install := func(args ...string) string {
		cmd := exec.Command(filepath.Join(binDir, "trod"), append([]string{"install", "--to", filepath.Join(e.root, "bin")}, args...)...)
		cmd.Env = append(append([]string{}, e.vars...), "SHELL=/bin/bash")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("install: %v\n%s", err, out)
		}
		return string(out)
	}
	install("zsh", "fish")
	out := install()
	expectOutput(t, out, "Set up zsh in", "Set up fish in")
	if strings.Contains(out, "Set up bash") {
		t.Fatalf("the upgrade set up another shell:\n%s", out)
	}
}

// TestBashStartupFileOnAMac picks the file a login bash reads: the one
// that exists, so that a new .bash_profile does not hide a .profile.
func TestBashStartupFileOnAMac(t *testing.T) {
	home := t.TempDir()
	for system, want := range map[string]string{"linux": ".bashrc", "darwin": ".bash_profile"} {
		if got := bashStartupFile(home, system); got != filepath.Join(home, want) {
			t.Fatalf("on %s, got %s, want %s", system, got, want)
		}
	}
	os.WriteFile(filepath.Join(home, ".profile"), nil, 0o600)
	if got := bashStartupFile(home, "darwin"); got != filepath.Join(home, ".profile") {
		t.Fatalf("got %s, want the .profile that exists", got)
	}
}

// TestInstallChecksTheStartupFileFirst refuses a .bashrc with only the end
// line of a trod block before it installs anything, then installs into a
// .bashrc that links to a file that does not exist yet.
func TestInstallChecksTheStartupFileFirst(t *testing.T) {
	e := newEnv(t)
	home := filepath.Join(e.root, "home")
	bashrc := filepath.Join(home, ".bashrc")
	stray := "alias ll='ls -l'\n" + blockEnd + "\n"
	os.WriteFile(bashrc, []byte(stray), 0o600)
	to := filepath.Join(e.root, "bin")
	install := func() (string, error) {
		cmd := exec.Command(filepath.Join(binDir, "trod"), "install", "--to", to, "bash")
		cmd.Env = e.vars
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := install(); err == nil || !strings.Contains(out, "has no") {
		t.Fatalf("install accepted the end line of a trod block without its start line: %v\n%s", err, out)
	}
	if readFile(t, bashrc) != stray {
		t.Fatalf("install changed %s:\n%s", bashrc, readFile(t, bashrc))
	}
	if _, err := os.Stat(filepath.Join(to, "trod")); err == nil {
		t.Fatalf("install copied trod before it refused the startup file")
	}

	dotfile := filepath.Join(home, "dotfiles", "bashrc")
	os.MkdirAll(filepath.Dir(dotfile), 0o700)
	os.Remove(bashrc)
	os.Symlink(dotfile, bashrc)
	if out, err := install(); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if target, err := os.Readlink(bashrc); err != nil || target != dotfile {
		t.Fatalf(".bashrc no longer links to %s: %q, %v", dotfile, target, err)
	}
	if !strings.Contains(readFile(t, dotfile), blockEnd) {
		t.Fatalf("trod was not added to %s:\n%s", dotfile, readFile(t, dotfile))
	}
}

// TestReleaseFolder builds the release files into a folder, as on a USB key
// mounted without permission to run programs, and installs from it. Then it
// installs them as from GitHub, with trod.sh piped into sh, and with trod.sh
// saved on its own in a folder of other things.
func TestReleaseFolder(t *testing.T) {
	e := newEnv(t)
	e.removeVar("TROD_PATH")
	key := filepath.Join(e.root, "key")
	if out, err := exec.Command("sh", "build-release.sh", key).CombinedOutput(); err != nil {
		t.Fatalf("build-release.sh: %v\n%s", err, out)
	}

	for name, machine := range map[string]elf.Machine{"trod-linux-amd64": elf.EM_X86_64, "trod-linux-arm64": elf.EM_AARCH64} {
		f, err := elf.Open(filepath.Join(key, name))
		if err != nil {
			t.Fatal(err)
		}
		if f.Machine != machine {
			t.Errorf("%s is built for %v", name, f.Machine)
		}
		for _, prog := range f.Progs {
			if prog.Type == elf.PT_INTERP {
				t.Errorf("%s needs the system's C library", name)
			}
		}
		f.Close()
	}
	mac, err := macho.Open(filepath.Join(key, "trod-darwin-arm64"))
	if err != nil {
		t.Fatal(err)
	}
	signed := false
	for _, load := range mac.Loads {
		signed = signed || macho.LoadCmd(mac.ByteOrder.Uint32(load.Raw())) == 0x1d
	}
	if mac.Cpu != macho.CpuArm64 || !signed {
		t.Errorf("the Mac build is for %v, signed: %v", mac.Cpu, signed)
	}
	mac.Close()

	filepath.WalkDir(key, func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			os.Chmod(path, 0o644)
		}
		return err
	})
	e.installWith(exec.Command("sh", filepath.Join(key, "trod.sh"), "bash"))

	piped := newEnv(t)
	piped.removeVar("TROD_PATH")
	piped.setVar("TROD_RELEASES", "file://"+key)
	cmd := exec.Command("sh", "-s", "bash")
	script, _ := os.Open(filepath.Join(key, "trod.sh"))
	defer script.Close()
	cmd.Stdin = script
	expectOutput(t, piped.installWith(cmd), "Downloading trod...")

	saved := newEnv(t)
	saved.removeVar("TROD_PATH")
	saved.setVar("TROD_RELEASES", "file://"+key)
	downloads := filepath.Join(saved.root, "home", "Downloads")
	copyFile(t, filepath.Join(key, "trod.sh"), filepath.Join(downloads, "trod.sh"))
	copyFile(t, filepath.Join(key, "trod.sh"), filepath.Join(downloads, "recipes", "soup.txt"))
	expectOutput(t, saved.installWith(exec.Command("sh", filepath.Join(downloads, "trod.sh"), "bash")), "Downloading trod...")
}

// TestCutOffInstallerDoesNothing pipes a trod.sh that lost its end, as a
// download that broke off would, into sh.
func TestCutOffInstallerDoesNothing(t *testing.T) {
	e := newEnv(t)
	e.setVar("TROD_RELEASES", "file://"+filepath.Join(e.root, "no-release"))
	script := strings.TrimSpace(readFile(t, "trod.sh"))
	cmd := exec.Command("sh", "-s", "bash")
	cmd.Env = e.vars
	cmd.Stdin = strings.NewReader(script[:strings.LastIndex(script, "\n")])
	if out, _ := cmd.CombinedOutput(); strings.Contains(string(out), "Downloading") {
		t.Fatalf("a cut-off trod.sh ran:\n%s", out)
	}
}

// TestInstallFromSource runs trod.sh from a copy of the source code, which
// builds trod with Go.
func TestInstallFromSource(t *testing.T) {
	e := newEnvWithSource(t)
	e.removeVar("TROD_PATH")
	e.installWith(exec.Command("sh", "trod.sh", "bash"))
}

// TestInstallFromSourceNeedsGo runs trod.sh from a copy of the source code
// on a computer without Go.
func TestInstallFromSourceNeedsGo(t *testing.T) {
	e := newEnv(t)
	tools := filepath.Join(e.root, "tools")
	os.MkdirAll(tools, 0o700)
	for _, tool := range []string{"uname", "dirname", "mktemp", "rm"} {
		path, err := exec.LookPath(tool)
		if err != nil {
			t.Fatal(err)
		}
		os.Symlink(path, filepath.Join(tools, tool))
	}
	e.setVar("PATH", tools)
	cmd := exec.Command("sh", "trod.sh", "bash")
	cmd.Env = e.vars
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "needs Go 1.26 or newer") {
		t.Fatalf("trod.sh does not say that it needs Go: %v\n%s", err, out)
	}
}

// installWith runs trod.sh and checks that the installed trod finds the
// recipes that came with it.
func (e *testEnv) installWith(cmd *exec.Cmd) string {
	e.t.Helper()
	cmd.Env = e.vars
	out, err := cmd.CombinedOutput()
	if err != nil {
		e.t.Fatalf("%v: %v\n%s", cmd.Args, err, out)
	}
	installed := filepath.Join(e.root, "home", ".local", "bin", "trod")
	expectOutput(e.t, string(out), "Installed "+installed, "Copied 2 recipe files")

	check := exec.Command(installed, "check")
	check.Env = e.vars
	listing, err := check.CombinedOutput()
	if err != nil || !strings.Contains(string(listing), "trod/trod_upgrade") {
		e.t.Fatalf("the installed trod does not see the recipes: %v\n%s", err, listing)
	}
	return string(out)
}

func (e *testEnv) setVar(name, value string) {
	e.removeVar(name)
	e.vars = append(e.vars, name+"="+value)
}

func (e *testEnv) removeVar(name string) {
	var kept []string
	for _, v := range e.vars {
		if !strings.HasPrefix(v, name+"=") {
			kept = append(kept, v)
		}
	}
	e.vars = kept
}

func (e *testEnv) daemonPID() string {
	data, _ := os.ReadFile(filepath.Join(e.root, "run", "trod", "daemon.pid"))
	return strings.TrimSpace(string(data))
}

func (e *testEnv) install(dir, shell string) string {
	e.t.Helper()
	shellPath, err := exec.LookPath(shell)
	if err != nil {
		e.t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(dir, "trod"), "install")
	cmd.Env = append(append([]string{}, e.vars...), "SHELL="+shellPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		e.t.Fatalf("install: %v:\n%s", err, out)
	}
	return string(out)
}

// writeStartupFile gives the shell a plain prompt, as a user's own startup
// file would, and returns the file trod install should set up.
func writeStartupFile(t *testing.T, home, shell string) string {
	switch shell {
	case "bash":
		os.WriteFile(filepath.Join(home, ".bashrc"), []byte("PS1='$ '\n"), 0o600)
		return filepath.Join(home, ".bashrc")
	case "zsh":
		os.WriteFile(filepath.Join(home, ".zshrc"), []byte("PS1='%% '\n"), 0o600)
		return filepath.Join(home, ".zshrc")
	}
	fish := filepath.Join(home, ".config", "fish")
	os.MkdirAll(fish, 0o700)
	os.WriteFile(filepath.Join(fish, "config.fish"), []byte("function fish_prompt; echo -n '> '; end\nfunction fish_greeting; end\n"), 0o600)
	return filepath.Join(fish, "conf.d", "trod.fish")
}

func expectOutput(t *testing.T, out string, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if !strings.Contains(out, line) {
			t.Fatalf("expected %q in:\n%s", line, out)
		}
	}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(to), 0o700)
	if err := os.WriteFile(to, data, 0o755); err != nil {
		t.Fatal(err)
	}
}

func appendTo(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(text)
	f.Close()
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func processEnds(pid string) bool {
	n, err := strconv.Atoi(pid)
	if err != nil || n <= 0 {
		return false
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(n, 0) != nil {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}
