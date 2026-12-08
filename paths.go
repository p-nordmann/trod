package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func runtimeDir() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "trod")
	}
	return filepath.Join(os.TempDir(), fmt.Sprintf("trod-%d", os.Getuid()))
}

// makeRuntimeDir creates the folder for the daemon's socket, or checks that
// the one already there is this user's alone: in a shared /tmp, another user
// could have made it first.
func makeRuntimeDir() error {
	dir := runtimeDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || !ok || int(stat.Uid) != os.Getuid() || info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s must be a folder that only you can open", dir)
	}
	return nil
}

func stateDir() string {
	if dir := os.Getenv("XDG_STATE_HOME"); dir != "" {
		return filepath.Join(dir, "trod")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "trod")
}

func socketPath() string { return filepath.Join(runtimeDir(), "daemon.sock") }

// recipeRoots lists the folders searched for recipes: $TROD_PATH
// (colon-separated), or ~/.config/trod/recipes with the folders and sources
// in the settings.
func recipeRoots() []string {
	if path := os.Getenv("TROD_PATH"); path != "" {
		var roots []string
		for _, root := range strings.Split(path, ":") {
			if root != "" {
				abs, err := filepath.Abs(root)
				if err == nil {
					roots = append(roots, abs)
				}
			}
		}
		return roots
	}
	cfg, _ := loadConfig()
	roots := append([]string{defaultRecipeRoot()}, cfg.RecipeFolders...)
	for _, s := range cfg.Sources {
		roots = append(roots, sourceFolder(s.Name))
	}
	return roots
}
