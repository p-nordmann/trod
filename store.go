package main

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// A saved run lives in its own folder once the recipe reaches its first
// phase: the recipe sources it started with, and each phase's outcome.
type savedRun struct {
	ID       string       `json:"id"`
	Recipe   recipeInfo   `json:"recipe"`
	Revision string       `json:"revision"`
	Sources  []sourceFile `json:"sources"`
	Started  time.Time    `json:"started"`
}

type phaseRecord struct {
	Done  bool            `json:"done"`
	Value json.RawMessage `json:"value,omitempty"`
}

func runsDir() string { return filepath.Join(stateDir(), "runs") }

func runDir(id string) string { return filepath.Join(runsDir(), id) }

func saveRun(saved savedRun) error {
	if err := os.MkdirAll(runDir(saved.ID), 0o700); err != nil {
		return err
	}
	return writeJSONAtomically(filepath.Join(runDir(saved.ID), "run.json"), saved)
}

func loadSavedRuns() []savedRun {
	entries, _ := os.ReadDir(runsDir())
	var runs []savedRun
	for _, entry := range entries {
		var saved savedRun
		if readJSON(filepath.Join(runsDir(), entry.Name(), "run.json"), &saved) == nil {
			runs = append(runs, saved)
		}
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].Started.After(runs[j].Started) })
	return runs
}

func loadPhases(id string) map[string]phaseRecord {
	phases := map[string]phaseRecord{}
	readJSON(filepath.Join(runDir(id), "phases.json"), &phases)
	return phases
}

func savePhases(id string, phases map[string]phaseRecord) error {
	return writeJSONAtomically(filepath.Join(runDir(id), "phases.json"), phases)
}

func forgetRun(id string) {
	if runIDPattern.MatchString(id) {
		os.RemoveAll(runDir(id))
	}
}

func readJSON(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}

// writeFileAtomically replaces path in one step, so a crash leaves either the
// old file or the new one. Once the file is replaced it reports success,
// even if the folder cannot be synced.
func writeFileAtomically(path string, data []byte, mode fs.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".trod-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		dir.Sync()
		dir.Close()
	}
	return nil
}

func writeJSONAtomically(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomically(path, data, 0o600)
}
