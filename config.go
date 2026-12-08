package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
)

// config holds the settings in ~/.config/trod/config.toml.
type config struct {
	Mouse         bool           `toml:"mouse"`
	RecipeFolders []string       `toml:"recipe_folders"`
	Sources       []recipeSource `toml:"sources"`
	Jev           jevSettings    `toml:"jev"`
}

func defaultConfig() config {
	return config{Mouse: true, Jev: jevSettings{Model: "jev-latest", URL: "https://api.typesafe.ai/v1/systemone"}}
}

type recipeSource struct {
	Name   string `toml:"name"`
	URL    string `toml:"url"`
	Branch string `toml:"branch"`
}

func configHome() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config")
}

func configDir() string { return filepath.Join(configHome(), "trod") }

func defaultRecipeRoot() string { return filepath.Join(configDir(), "recipes") }

func configPath() string { return filepath.Join(configDir(), "config.toml") }

func sourceFolder(name string) string {
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(dir, "trod", "sources", name)
}

var sourceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// loadConfig reads the settings. Without a file, every setting has its
// default. With mistakes in it, the error lists them, and the settings are
// whatever could be read.
func loadConfig() (config, error) {
	cfg := defaultConfig()
	path := configPath()
	meta, err := toml.DecodeFile(path, &cfg)
	if os.IsNotExist(err) {
		return defaultConfig(), nil
	}
	if err != nil {
		return defaultConfig(), fmt.Errorf("%s: %v", path, err)
	}
	var problems []string
	for _, key := range meta.Undecoded() {
		problems = append(problems, fmt.Sprintf("unknown setting %s", key))
	}
	home, _ := os.UserHomeDir()
	var folders []string
	for _, folder := range cfg.RecipeFolders {
		switch {
		case strings.HasPrefix(folder, "~/"):
			folders = append(folders, filepath.Join(home, folder[2:]))
		case filepath.IsAbs(folder):
			folders = append(folders, folder)
		default:
			problems = append(problems, fmt.Sprintf("recipe_folders: %q must start with / or ~/", folder))
		}
	}
	var sources []recipeSource
	seen := map[string]bool{}
	for _, s := range cfg.Sources {
		switch {
		case !sourceName.MatchString(s.Name):
			problems = append(problems, fmt.Sprintf("sources: name %q must be one word, such as team", s.Name))
		case seen[s.Name]:
			problems = append(problems, fmt.Sprintf("sources: two sources are named %s", s.Name))
		case s.URL == "":
			problems = append(problems, fmt.Sprintf("sources: %s needs a url", s.Name))
		default:
			sources = append(sources, s)
		}
		seen[s.Name] = true
	}
	cfg.RecipeFolders, cfg.Sources = folders, sources
	if cfg.Jev.Enabled && cfg.Jev.APIKey == "" {
		problems = append(problems, "jev: enabled, but there is no api_key")
	}
	if info, err := os.Stat(path); err == nil && cfg.Jev.APIKey != "" && info.Mode().Perm()&0o077 != 0 {
		problems = append(problems, "jev: the file holds an API key, but others can read it; run chmod 600 "+path)
	}
	if len(problems) > 0 {
		return cfg, fmt.Errorf("%s: %s", path, strings.Join(problems, "; "))
	}
	return cfg, nil
}
