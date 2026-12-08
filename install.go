package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	blockStart = "# >>> trod >>>"
	blockEnd   = "# <<< trod <<<"
)

// install copies this binary into the user's bin folder, sets up their
// shells, and copies the recipes that sit next to the binary. Running it
// again upgrades in place.
func install(args []string) int {
	dir, shells, err := parseInstallArgs(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "trod:", err)
		fmt.Fprintln(os.Stderr, "usage: trod install [--to DIR] [bash] [zsh] [fish]")
		return exitProblem
	}
	source := trodBinary()
	target := filepath.Join(dir, "trod")
	var files []startupFile
	for _, shell := range shells {
		file, err := prepareStartupFile(shell, target)
		if err != nil {
			fmt.Fprintf(os.Stderr, "trod: cannot set up %s: %v\n", shell, err)
			return exitProblem
		}
		files = append(files, file)
	}
	if err := installBinary(source, target); err != nil {
		fmt.Fprintln(os.Stderr, "trod: cannot install the binary:", err)
		return exitProblem
	}
	fmt.Println("Installed", target)
	for i, file := range files {
		if err := file.write(); err != nil {
			fmt.Fprintf(os.Stderr, "trod: cannot set up %s: %v\n", shells[i], err)
			return exitProblem
		}
		fmt.Printf("Set up %s in %s\n", shells[i], file.path)
		for _, line := range file.others {
			fmt.Printf("  %s also loads trod on its own: %q. Remove that line.\n", file.path, line)
		}
	}
	recipes := filepath.Join(filepath.Dir(source), "recipes")
	if info, err := os.Stat(recipes); err == nil && info.IsDir() && filepath.Dir(source) != dir {
		if err := installRecipes(recipes, defaultRecipeRoot()); err != nil {
			fmt.Fprintln(os.Stderr, "trod: cannot copy the recipes:", err)
			return exitProblem
		}
	}
	warnAboutOtherCopies(target)
	fmt.Println("Open a new terminal, or run: exec $SHELL. Then press ctrl-g at the prompt.")
	return 0
}

func parseInstallArgs(args []string) (string, []string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", nil, err
	}
	dir := filepath.Join(home, ".local", "bin")
	var shells []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--to":
			if i+1 >= len(args) {
				return "", nil, fmt.Errorf("--to needs a folder")
			}
			i++
			if dir, err = filepath.Abs(args[i]); err != nil {
				return "", nil, err
			}
		case "bash", "zsh", "fish":
			shells = append(shells, args[i])
		default:
			return "", nil, fmt.Errorf("unknown argument %s", args[i])
		}
	}
	if len(shells) == 0 {
		shells = findShellsSetUp()
	}
	if len(shells) == 0 {
		shell := filepath.Base(os.Getenv("SHELL"))
		if ctrlG[shell] == "" {
			return "", nil, fmt.Errorf(`cannot tell your shell from $SHELL; name it, bash, zsh or fish, as in "trod install bash" or "curl -fsSL https://trod.sh/install | sh -s bash"`)
		}
		shells = []string{shell}
	}
	return dir, shells, nil
}

// findShellsSetUp lists the shells an earlier install set up.
func findShellsSetUp() []string {
	var shells []string
	for _, shell := range []string{"bash", "zsh", "fish"} {
		path, err := findStartupFile(shell)
		if err != nil {
			continue
		}
		if text, err := os.ReadFile(path); err == nil && strings.Contains(string(text), blockStart) {
			shells = append(shells, shell)
		}
	}
	return shells
}

// installBinary replaces target in one step, so terminals running the old
// copy keep working until they start the new one.
func installBinary(source, target string) error {
	if same, _ := sameFile(source, target); same {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	return writeFileAtomically(target, data, 0o755)
}

func sameFile(a, b string) (bool, error) {
	ia, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	ib, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(ia, ib), nil
}

// A startupFile is a shell's startup file as install will write it, and
// the lines already in it that load trod on their own.
type startupFile struct {
	path   string
	text   string
	mode   fs.FileMode
	others []string
}

// prepareStartupFile works out the startup file that loads the adapter,
// without writing it. bash and zsh get a marked block, replaced on later
// installs; fish gets its own file.
func prepareStartupFile(shell, binary string) (startupFile, error) {
	path, err := findStartupFile(shell)
	if err != nil {
		return startupFile{}, err
	}
	if shell == "fish" {
		text := fmt.Sprintf("%s\n%s init fish | source\n%s\n", blockStart, fishQuote(binary), blockEnd)
		return startupFile{path: path, text: text, mode: 0o644}, nil
	}
	block := fmt.Sprintf("%s\neval \"$(%s init %s)\"\n%s\n", blockStart, posixQuote(binary), shell, blockEnd)
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return startupFile{}, err
	}
	text, others, err := replaceBlock(string(old), block)
	if err != nil {
		return startupFile{}, fmt.Errorf("%s: %v", path, err)
	}
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	return startupFile{path: path, text: text, mode: mode, others: others}, nil
}

func findStartupFile(shell string) (string, error) {
	if shell == "fish" {
		return filepath.Join(configHome(), "fish", "conf.d", "trod.fish"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if shell == "bash" {
		return followLink(bashStartupFile(home, runtime.GOOS)), nil
	}
	dir := os.Getenv("ZDOTDIR")
	if dir == "" {
		dir = home
	}
	return followLink(filepath.Join(dir, ".zshrc")), nil
}

// bashStartupFile is the file bash reads in a new terminal. On a Mac,
// terminals start login shells: those skip ~/.bashrc and read only the
// first of three other files.
func bashStartupFile(home, system string) string {
	if system != "darwin" {
		return filepath.Join(home, ".bashrc")
	}
	for _, name := range []string{".bash_profile", ".bash_login", ".profile"} {
		if _, err := os.Stat(filepath.Join(home, name)); err == nil {
			return filepath.Join(home, name)
		}
	}
	return filepath.Join(home, ".bash_profile")
}

// followLink returns the file path leads to, so that writing it keeps the
// link. A link to a file that does not exist yet is followed one step.
func followLink(path string) string {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		return target
	}
	target, err := os.Readlink(path)
	if err != nil {
		return path
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	return target
}

func (f startupFile) write() error {
	if err := os.MkdirAll(filepath.Dir(f.path), 0o755); err != nil {
		return err
	}
	return writeFileAtomically(f.path, []byte(f.text), f.mode)
}

// replaceBlock puts block where the previous one was, or at the end.
func replaceBlock(text, block string) (string, []string, error) {
	var kept []string
	var others []string
	inside, placed := false, false
	lines := strings.SplitAfter(text, "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == blockStart:
			inside = true
			if !placed {
				kept = append(kept, block)
				placed = true
			}
		case trimmed == blockEnd:
			if !inside {
				return "", nil, fmt.Errorf("the line %q has no %q line before it; add it, or remove trod's lines", blockEnd, blockStart)
			}
			inside = false
		case inside:
		default:
			if strings.Contains(line, "trod init") && !strings.HasPrefix(trimmed, "#") {
				others = append(others, trimmed)
			}
			kept = append(kept, line)
		}
	}
	if inside {
		return "", nil, fmt.Errorf("the line %q has no %q line after it; add it, or remove trod's lines", blockStart, blockEnd)
	}
	result := strings.Join(kept, "")
	if !placed {
		if result != "" && !strings.HasSuffix(result, "\n") {
			result += "\n"
		}
		if result != "" {
			result += "\n"
		}
		result += block
	}
	return result, others, nil
}

func posixQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// installRecipes copies recipe files into target, leaving out hidden ones
// such as a .git folder. A file edited there since the last install is kept.
// When its version here is not the one installed before, that new version
// goes next to it, until the file is that version. The list of what was
// installed, with checksums, lives in .installed.
func installRecipes(source, target string) error {
	manifest := filepath.Join(target, ".installed")
	installed := map[string]string{}
	readJSON(manifest, &installed)
	var kept, copied []string
	err := filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != source && strings.HasPrefix(entry.Name(), ".") {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(source, path)
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		dest := filepath.Join(target, rel)
		current, err := os.ReadFile(dest)
		switch {
		case err == nil && (bytes.Equal(current, data) || checksum(data) == installed[rel]):
		case err == nil && checksum(current) != installed[rel]:
			if err := writeFileAtomically(dest+".new", data, 0o644); err != nil {
				return err
			}
			kept = append(kept, rel)
			return nil
		default:
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return err
			}
			if err := writeFileAtomically(dest, data, 0o644); err != nil {
				return err
			}
			copied = append(copied, rel)
		}
		os.Remove(dest + ".new")
		installed[rel] = checksum(data)
		return nil
	})
	if err != nil {
		return err
	}
	data, _ := json.MarshalIndent(installed, "", "  ")
	if err := writeFileAtomically(manifest, data, 0o644); err != nil {
		return err
	}
	if len(copied) > 0 {
		fmt.Printf("Copied %d recipe files to %s\n", len(copied), target)
	} else if len(kept) == 0 {
		fmt.Println("Recipes in", target, "are up to date")
	}
	for _, rel := range kept {
		fmt.Printf("  Kept your edited %s; the new version is in %s\n", rel, filepath.Join(target, rel+".new"))
	}
	return nil
}

func checksum(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// warnAboutOtherCopies points out other trod binaries on PATH, which
// would run instead of the installed one when typed by name.
func warnAboutOtherCopies(target string) {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		other := filepath.Join(dir, "trod")
		if info, err := os.Stat(other); err != nil || info.IsDir() {
			continue
		}
		if same, _ := sameFile(other, target); !same {
			fmt.Printf("Another trod is on your PATH: %s. You may want to remove it.\n", other)
		}
		return
	}
}
