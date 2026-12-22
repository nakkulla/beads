package main

import (
	"os"
	"path/filepath"
	"testing"
)

// chdirTempBeads points FindBeadsDir at a fresh workspace for one test.
func chdirTempBeads(t *testing.T) {
	t.Helper()
	tmpDir := t.TempDir()
	beadsDir := filepath.Join(tmpDir, ".beads")
	if err := os.MkdirAll(beadsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(beadsDir, "config.yaml"), []byte{}, 0644); err != nil {
		t.Fatal(err)
	}
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origDir) })
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatal(err)
	}
}

// setSandboxFlag marks --sandbox as explicitly passed for one test.
func setSandboxFlag(t *testing.T) {
	t.Helper()
	flag := rootCmd.PersistentFlags().Lookup("sandbox")
	origMode, origChanged := sandboxMode, flag.Changed
	t.Cleanup(func() {
		sandboxMode = origMode
		flag.Changed = origChanged
	})
	if err := rootCmd.PersistentFlags().Set("sandbox", "true"); err != nil {
		t.Fatal(err)
	}
}

func TestShowSandboxExplicitFlagKeepsLastTouched(t *testing.T) {
	chdirTempBeads(t)
	SetLastTouchedID("bd-old")
	setSandboxFlag(t)

	markShown(showCmd, "bd-new")

	if got := GetLastTouchedID(); got != "bd-old" {
		t.Errorf("GetLastTouchedID() = %q, want %q", got, "bd-old")
	}
}

func TestShowSandboxAutoDetectedStillRecordsLastTouched(t *testing.T) {
	chdirTempBeads(t)
	SetLastTouchedID("bd-old")
	origMode := sandboxMode
	t.Cleanup(func() { sandboxMode = origMode })
	sandboxMode = true

	markShown(showCmd, "bd-new")

	if got := GetLastTouchedID(); got != "bd-new" {
		t.Errorf("GetLastTouchedID() = %q, want %q", got, "bd-new")
	}
}
