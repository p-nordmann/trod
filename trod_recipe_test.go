package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// These tests run the recipes in recipes/trod.recipe, which manage trod
// itself, with a fake editor and a clone of this repository.

func TestWriteANewRecipe(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newEnv(t)
			e.setVar("VISUAL", "fake-editor")
			s := e.open(shell)
			s.startRecipe("new recipe", "Write a new recipe")
			s.waitFor("? Which topic is it about?")
			s.text("vpn")
			s.keys("Enter")
			s.waitFor("? What does it do?")
			s.text("Connect to the VPN")
			s.keys("Enter")
			s.waitFor("NEXT STEP", "mkdir -p")
			s.keys("Enter")
			s.waitFor("NEXT STEP", `fake-editor "$file"`)
			s.keys("Enter")
			s.waitFor("NEXT STEP", "$ trod check 2>&1 >/dev/null")
			s.keys("Enter")
			s.waitFor("unknown directive @nonsense", "? Open the file again to fix it?")
			s.keys("Enter")
			s.waitFor("NEXT STEP", `fake-editor "$file"`)
			s.keys("Enter")
			s.waitFor("NEXT STEP", "$ trod check 2>&1 >/dev/null")
			s.keys("Enter")
			s.waitFor("✓ Finished")

			recipe := readFile(t, filepath.Join(e.root, "recipes", "vpn.recipe"))
			if !strings.Contains(recipe, `@recipe connect_to_the_vpn "Connect to the VPN"`) || strings.Contains(recipe, "@nonsense") {
				t.Fatalf("unexpected recipe:\n%s", recipe)
			}
			s.keys("Enter")
			s.startRecipe("connect to the vpn", "Connect to the VPN")
			s.waitFor("NEXT STEP", "$ ls")
		})
	}
}

func TestEditARecipe(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newEnv(t)
			mine := filepath.Join(e.root, "mine")
			os.MkdirAll(mine, 0o700)
			os.WriteFile(filepath.Join(mine, "notes.recipe"), []byte("@recipe take_a_note \"Take a note\"\n\necho note\n"), 0o600)
			e.setVar("TROD_PATH", mine+":"+filepath.Join(e.root, "recipes"))
			e.setVar("VISUAL", "fake-editor")
			s := e.open(shell)
			s.startRecipe("edit a recipe", "Edit a recipe")
			s.waitFor("? Which file?", "notes.recipe")
			s.text("notes.recipe")
			s.keys("Enter")
			s.waitFor("NEXT STEP", `fake-editor "$file"`)
			s.keys("Enter")
			s.waitFor("NEXT STEP", "$ trod check 2>&1 >/dev/null")
			s.keys("Enter")
			s.waitFor("unknown directive @nonsense", "? Open the file again to fix it?")
			s.text("no")
			s.keys("Enter")
			s.waitFor("✓ Finished")
			if !strings.HasSuffix(readFile(t, filepath.Join(mine, "notes.recipe")), "@nonsense\n") {
				t.Fatalf("the editor did not open notes.recipe")
			}
		})
	}
}

func TestPutTrodOnAUSBKey(t *testing.T) {
	e := newEnvWithRelease(t)
	key := filepath.Join(e.root, "key")
	os.MkdirAll(key, 0o700)
	s := e.open("bash")
	s.startRecipe("usb key", "Put trod on a USB key")
	s.waitFor("? Which folder is the USB key?")
	s.text(key)
	s.keys("Enter")
	s.waitFor("NEXT STEP", "curl -fsSL")
	s.keys("Enter")
	s.waitFor("NEXT STEP", "tar xzf")
	s.keys("Enter")
	s.waitFor("NEXT STEP", "echo")
	s.keys("Enter")
	s.waitFor("✓ Finished")
	for _, file := range []string{"trod.sh", "trod-linux-amd64", "trod-linux-arm64", "trod-darwin-arm64", "recipes/trod.recipe", "recipes/slow.recipe"} {
		if _, err := os.Stat(filepath.Join(key, "trod", file)); err != nil {
			t.Errorf("the key has no %s", file)
		}
	}
}

func TestUpgradeTrod(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newEnvWithRelease(t)
			s := e.open(shell)
			s.startRecipe("upgrade", "Upgrade trod")
			s.waitFor("NEXT STEP", `script=$(curl -fsSL "$1/trod.sh")`)
			s.keys("Enter")
			s.waitFor("✓ Finished")
			s.keys("Enter")
			s.waitFor("Installed " + filepath.Join(e.root, "home", ".local", "bin", "trod"))
		})
	}
}

func TestUpgradeTrodSaysWhenTheDownloadFails(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newEnv(t)
			e.setVar("TROD_RELEASES", "file://"+filepath.Join(e.root, "no-release"))
			s := e.open(shell)
			s.startRecipe("upgrade", "Upgrade trod")
			s.waitFor("NEXT STEP", "curl -fsSL")
			s.keys("Enter")
			s.waitFor("✗ FAILED with status")
		})
	}
}

// TestImportRecipes imports a colleague's recipes from a git repository,
// replacing a recipe that differs from ours.
func TestImportRecipes(t *testing.T) {
	e := newEnv(t)
	e.setVar("XDG_CACHE_HOME", filepath.Join(e.root, "cache"))
	shared := filepath.Join(e.root, "shared")
	os.MkdirAll(filepath.Join(shared, "recipes"), 0o700)
	os.WriteFile(filepath.Join(shared, "recipes", "team.recipe"), []byte("@recipe hello \"Say hello to the team\"\n\necho hello team\n"), 0o600)
	copyFile(t, filepath.Join(e.root, "recipes", "kria.recipe"), filepath.Join(shared, "recipes", "kria.recipe"))
	appendTo(t, filepath.Join(shared, "recipes", "kria.recipe"), "# from the team\n")
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "recipes"}} {
		git := exec.Command("git", args...)
		git.Dir = shared
		if out, err := git.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	s := e.open("bash")
	s.startRecipe("import", "Import recipes")
	s.waitFor("? Where are the recipes?")
	s.text("file://" + shared)
	s.keys("Enter")
	s.waitFor("NEXT STEP", "git clone")
	s.keys("Enter")
	s.waitFor("Yours differ from the ones you import: kria.recipe", "? Replace yours?")
	s.keys("Enter")
	s.waitFor("NEXT STEP", "mkdir -p")
	s.keys("Enter")
	s.waitFor("NEXT STEP", "trod check")
	s.keys("Enter")
	s.waitFor("✓ Finished")
	s.keys("Enter")
	s.waitFor("Imported team.recipe", "team/hello")

	if !strings.HasSuffix(readFile(t, filepath.Join(e.root, "recipes", "kria.recipe")), "# from the team\n") {
		t.Fatalf("kria.recipe was not replaced")
	}
	s.startRecipe("hello", "Say hello to the team")
	s.waitFor("NEXT STEP", "$ echo hello team")
}

func TestConfigureTrod(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newEnv(t)
			e.setVar("VISUAL", "fake-editor")
			s := e.open(shell)
			s.startRecipe("configure", "Configure trod")
			s.waitFor("NEXT STEP", "text=# trod settings.")
			s.keys("Enter")
			s.waitFor("NEXT STEP", `fake-editor "$file"`)
			s.keys("Enter")
			s.waitFor("NEXT STEP", "$ trod check 2>&1 >/dev/null")
			s.keys("Enter")
			s.waitFor("config.toml: toml:", "? Open the file again to fix it?")
			s.keys("Enter")
			s.waitFor("NEXT STEP", `fake-editor "$file"`)
			s.keys("Enter")
			s.waitFor("NEXT STEP", "$ trod check 2>&1 >/dev/null")
			s.keys("Enter")
			s.waitFor("✓ Finished")
			if !strings.Contains(readFile(t, filepath.Join(e.root, "home", ".config", "trod", "config.toml")), "\nmouse = true\n") {
				t.Fatalf("the settings file does not list the settings")
			}
		})
	}
}

// TestConfigureTrodKeepsTheSettings runs the step that writes the settings
// file although there is one by then.
func TestConfigureTrodKeepsTheSettings(t *testing.T) {
	for _, shell := range availableShells(t) {
		t.Run(shell, func(t *testing.T) {
			e := newEnv(t)
			e.setVar("VISUAL", "fake-editor")
			s := e.open(shell)
			s.startRecipe("configure", "Configure trod")
			s.waitFor("NEXT STEP", "text=# trod settings.")
			settings := filepath.Join(e.root, "home", ".config", "trod", "config.toml")
			os.MkdirAll(filepath.Dir(settings), 0o700)
			os.WriteFile(settings, []byte("mouse = false\n"), 0o600)
			s.keys("Enter")
			s.waitFor("NEXT STEP", `fake-editor "$file"`)
			if text := readFile(t, settings); text != "mouse = false\n" {
				t.Fatalf("the settings were replaced:\n%s", text)
			}
		})
	}
}

// TestSettings reads recipes from a folder, through a link, and a git
// repository named in the settings, and turns the mouse off.
func TestSettings(t *testing.T) {
	e := newEnv(t)
	e.removeVar("TROD_PATH")
	shared := filepath.Join(e.root, "shared")
	os.MkdirAll(shared, 0o700)
	os.WriteFile(filepath.Join(shared, "team.recipe"), []byte("@recipe hello \"Say hello to the team\"\n\necho hello team\n"), 0o600)
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "recipes"}} {
		git := exec.Command("git", args...)
		git.Dir = shared
		if out, err := git.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	linked := filepath.Join(e.root, "linked")
	os.Symlink(filepath.Join(e.root, "recipes"), linked)
	settings := filepath.Join(e.root, "home", ".config", "trod", "config.toml")
	os.MkdirAll(filepath.Dir(settings), 0o700)
	os.WriteFile(settings, []byte(`mouse = false
recipe_folders = ["`+linked+`"]

[[sources]]
name = "team"
url = "file://`+shared+`"
`), 0o600)

	s := e.open("bash")
	s.startRecipe("sources", "Update recipe sources")
	if flag := strings.TrimSpace(s.tmux("display-message", "-p", "#{mouse_button_flag}")); flag != "0" {
		t.Fatalf("the tray reports the mouse although the settings turn it off")
	}
	s.waitFor("NEXT STEP", "git -C")
	s.keys("Enter")
	s.waitFor("NEXT STEP", "$ trod check")
	s.keys("Enter")
	s.waitFor("✓ Finished")
	s.keys("Enter")
	s.startRecipe("hello", "Say hello to the team")
	s.waitFor("NEXT STEP", "$ echo hello team")
	s.keys("Escape")
	s.waitGone("NEXT STEP")

	appendTo(t, settings, "colour = \"blue\"\n")
	s.openOverlay()
	s.waitFor("unknown setting sources.colour")
	check := exec.Command(filepath.Join(binDir, "trod"), "check")
	check.Env = e.vars
	if out, err := check.CombinedOutput(); err == nil || !strings.Contains(string(out), "unknown setting sources.colour") {
		t.Fatalf("trod check accepts an unknown setting: %v\n%s", err, out)
	}
}

// newEnvWithRelease is an environment where trod's recipes download the
// release files from a folder instead of GitHub.
func newEnvWithRelease(t *testing.T) *testEnv {
	e := newEnv(t)
	release := filepath.Join(e.root, "release")
	if out, err := exec.Command("sh", "build-release.sh", release).CombinedOutput(); err != nil {
		t.Fatalf("build-release.sh: %v\n%s", err, out)
	}
	e.setVar("TROD_RELEASES", "file://"+release)
	shell, _ := exec.LookPath("bash")
	e.setVar("SHELL", shell)
	return e
}

// newEnvWithSource is an environment where trod.sh can build trod with Go.
func newEnvWithSource(t *testing.T) *testEnv {
	e := newEnv(t)
	shell, _ := exec.LookPath("bash")
	e.setVar("SHELL", shell)
	for _, name := range []string{"GOCACHE", "GOMODCACHE", "GOPATH"} {
		value, err := exec.Command("go", "env", name).Output()
		if err != nil {
			t.Fatal(err)
		}
		e.setVar(name, strings.TrimSpace(string(value)))
	}
	return e
}
