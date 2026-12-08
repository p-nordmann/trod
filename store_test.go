package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestForgetOnlyTheRunNamed(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	kept := runDir("0a1b2c3d")
	os.MkdirAll(kept, 0o700)
	for _, id := range []string{"", ".", "..", "../runs", "0a1b2c3d/.."} {
		forgetRun(id)
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatalf("a saved run was deleted: %v", err)
	}
	forgetRun("0a1b2c3d")
	if _, err := os.Stat(filepath.Dir(kept)); err != nil {
		t.Fatalf("the folder of saved runs was deleted: %v", err)
	}
	if _, err := os.Stat(kept); err == nil {
		t.Fatalf("the run was not forgotten")
	}
}

// TestWriteReportsSuccessOnceTheFileIsThere writes into a folder that can
// be written but not opened, so the folder itself cannot be synced.
func TestWriteReportsSuccessOnceTheFileIsThere(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sealed")
	os.Mkdir(dir, 0o300)
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	path := filepath.Join(dir, "file")
	if err := writeFileAtomically(path, []byte("text"), 0o600); err != nil {
		t.Fatalf("the write reported a failure: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "text" {
		t.Fatalf("the file was not written: %q, %v", data, err)
	}
}
