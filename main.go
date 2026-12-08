package main

import (
	"embed"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

//go:embed shell
var adapters embed.FS

const version = "0.1.0"

const usage = `trod: runbooks in your shell.

Install it, then press ctrl-g at the prompt (or type trod):
  trod install                     copy trod to ~/.local/bin and set up your shell

Commands:
  trod install [--to DIR] [SHELL]  install or upgrade; SHELL is bash, zsh or fish
  trod init SHELL                  print the shell setup, to load it by hand
  trod check                       list recipes and report recipe errors
  trod version                     print the version

Recipes are read from $TROD_PATH (folders separated by :),
or from ~/.config/trod/recipes.
`

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		fmt.Print(usage)
		return
	}
	switch args[0] {
	case "help", "--help", "-h":
		fmt.Print(usage)
	case "version", "--version":
		fmt.Println("trod", version)
	case "init":
		os.Exit(printAdapter(args[1:]))
	case "install":
		os.Exit(install(args[1:]))
	case "check":
		os.Exit(check())
	case "ui":
		opts, err := parseUIOptions(args[1:])
		if err != nil {
			fmt.Fprintln(os.Stderr, "trod:", err)
			os.Exit(exitProblem)
		}
		os.Exit(runUI(opts))
	case "tee":
		if len(args) != 2 {
			os.Exit(exitProblem)
		}
		os.Exit(tee(args[1]))
	case "daemon":
		if err := runDaemon(); err != nil {
			fmt.Fprintln(os.Stderr, "trod daemon:", err)
			os.Exit(1)
		}
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(exitProblem)
	}
}

func parseUIOptions(args []string) (uiOptions, error) {
	var opts uiOptions
	for i := 0; i < len(args); i++ {
		value := func() string {
			i++
			if i < len(args) {
				return args[i]
			}
			return ""
		}
		switch args[i] {
		case "--shell":
			opts.shell = value()
		case "--pid":
			opts.pid, _ = strconv.Atoi(value())
		case "--channel":
			opts.channel = value()
		case "--paste":
			opts.paste = value() == "on"
		case "--adapter":
			opts.adapter, _ = strconv.Atoi(value())
		case "--status":
			status, err := strconv.Atoi(value())
			if err != nil {
				return opts, fmt.Errorf("bad --status")
			}
			opts.status = &status
		case "--":
			opts.query = strings.Join(args[i+1:], " ")
			i = len(args)
		default:
			return opts, fmt.Errorf("unknown option %s", args[i])
		}
	}
	if opts.shell == "" || opts.pid == 0 || opts.channel == "" {
		return opts, fmt.Errorf("ui needs --shell, --pid and --channel; use the shell function instead")
	}
	return opts, nil
}

// ctrlG is how each shell writes ctrl-g, the key that opens the tray.
var ctrlG = map[string]string{"bash": `\C-g`, "zsh": `^G`, "fish": `\cg`}

func printAdapter(args []string) int {
	if len(args) != 1 || ctrlG[args[0]] == "" {
		fmt.Fprintln(os.Stderr, "usage: trod init bash|zsh|fish")
		return exitProblem
	}
	shell := args[0]
	text, err := adapters.ReadFile("shell/trod." + shell)
	if err != nil {
		return exitProblem
	}
	quote := ansiQuote
	if shell == "fish" {
		quote = fishQuote
	}
	binary := quote(trodBinary())
	fmt.Print(strings.NewReplacer(
		"TROD_KEY", ctrlG[shell],
		"TROD_UI", fmt.Sprintf("command %s ui --adapter %d", binary, adapterVersion),
		"TROD_BIN", binary,
	).Replace(string(text)))
	return 0
}

// adapterVersion changes whenever the adapters and "trod ui" change how
// they talk, so a shell still holding an older adapter is told to reload.
const adapterVersion = 2

// trodBinary is the path adapters and steps call this program by, so they
// work whether or not its folder is on PATH.
func trodBinary() string {
	exe, err := os.Executable()
	if err != nil {
		return "trod"
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		return resolved
	}
	return exe
}

func check() int {
	cfg, configErr := loadConfig()
	if configErr != nil {
		fmt.Fprintln(os.Stderr, configErr)
	}
	lib := buildLibrary(readSources(recipeRoots()))
	for _, name := range cfg.Jev.Autopilot {
		if _, ok := lib.find(name); !ok {
			lib.problems = append(lib.problems, fmt.Sprintf("%s: jev: autopilot: no recipe is named %s", configPath(), name))
		}
	}
	for _, r := range lib.recipes {
		fmt.Printf("%-24s %s (%s:%d)\n", r.Topic+"/"+r.Name, r.Title, r.File, r.Line)
	}
	for _, p := range lib.problems {
		fmt.Fprintln(os.Stderr, p)
	}
	if len(lib.recipes) == 0 && len(lib.problems) == 0 {
		fmt.Fprintln(os.Stderr, "no recipes in", strings.Join(recipeRoots(), ":"))
	}
	if len(lib.problems) > 0 || configErr != nil {
		return 1
	}
	return 0
}

// tee shows a block's output on the terminal and keeps a copy for questions.
// It finishes even if the operator presses ctrl-c, so the copy is complete.
func tee(path string) int {
	signal.Ignore(syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTSTP)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		io.Copy(os.Stdout, os.Stdin)
		return 1
	}
	kept := 0
	buf := make([]byte, 32*1024)
	for {
		n, err := os.Stdin.Read(buf)
		if n > 0 {
			os.Stdout.Write(buf[:n])
			if kept < maxCaptured {
				f.Write(buf[:min(n, maxCaptured-kept)])
				kept += n
			}
		}
		if err != nil {
			break
		}
	}
	f.Close()
	os.WriteFile(path+".done", nil, 0o600)
	return 0
}
