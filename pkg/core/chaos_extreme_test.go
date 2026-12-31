// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package core_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/scriptk1d/siphon/pkg/core"
)

// TC-19 (P1): Corrupted tasks.json must be backed up as .corrupt.*.bak so subsequent saves do not
// permanently erase recoverable user history.
func TestChaos_TC19_CorruptTasksJSONPreservedAsBackup(t *testing.T) {
	stateDir := t.TempDir()
	dlDir := t.TempDir()
	tasksPath := filepath.Join(stateDir, "tasks.json")
	corruptPayload := []byte(`[{"spec":{"id":"tsk_lost","uri":"https://example.com/a.bin"},TRUNCATED`)
	if err := os.WriteFile(tasksPath, corruptPayload, 0o600); err != nil {
		t.Fatal(err)
	}

	mgr, err := core.NewManager(stateDir, dlDir)
	if err != nil {
		t.Fatalf("NewManager should survive corrupt tasks.json: %v", err)
	}
	if got := len(mgr.List()); got != 0 {
		t.Fatalf("expected empty task list after corrupt load, got %d", got)
	}

	entries, err := os.ReadDir(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	foundBak := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "tasks.json.corrupt.") && strings.HasSuffix(e.Name(), ".bak") {
			foundBak = true
			raw, rErr := os.ReadFile(filepath.Join(stateDir, e.Name()))
			if rErr != nil || string(raw) != string(corruptPayload) {
				t.Fatalf("corrupt backup content mismatch: err=%v", rErr)
			}
		}
	}
	if !foundBak {
		t.Fatalf("expected forensic backup tasks.json.corrupt.*.bak in %s", stateDir)
	}
}
