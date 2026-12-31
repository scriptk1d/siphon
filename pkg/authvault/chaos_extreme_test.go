// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package authvault

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TC-21 (P1): Corrupted auth_vault.json must not crash startup, must preserve a forensic
// .corrupt.*.bak copy, and must allow subsequent rule creation and reload cleanly.
func TestChaos_TC21_CorruptVaultBackupAndRecovery(t *testing.T) {
	dir := t.TempDir()
	vaultFile := filepath.Join(dir, "auth_vault.json")
	corrupt := []byte(`[{"id":"rule_1","host_glob":"example.com",CORRUPT_TRUNCATED`)
	if err := os.WriteFile(vaultFile, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}

	v, err := NewVault(dir)
	if err != nil {
		t.Fatalf("NewVault should survive corrupt auth_vault.json: %v", err)
	}
	if rules := v.ListRules(); len(rules) != 0 {
		t.Fatalf("expected 0 rules loaded from corrupt vault, got %d", len(rules))
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	foundBak := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "auth_vault.json.corrupt.") && strings.HasSuffix(e.Name(), ".bak") {
			foundBak = true
		}
	}
	if !foundBak {
		t.Fatalf("expected forensic backup auth_vault.json.corrupt.*.bak in %s", dir)
	}

	// Must remain usable: save a new rule and verify persistence across restart.
	v.AddRule(DomainCredentialRule{
		ID:       "r_recovered",
		Label:    "Recovered Rule",
		HostGlob: "downloads.example.com",
		Scheme:   SchemeBasic,
		Username: "alice",
		Secret:   "s3cr3t",
	})
	v2, err := NewVault(dir)
	if err != nil {
		t.Fatalf("NewVault reload failed: %v", err)
	}
	reloaded := v2.ListRules()
	if len(reloaded) != 1 || reloaded[0].HostGlob != "downloads.example.com" {
		t.Fatalf("expected recovered vault rule to persist across restart, got %+v", reloaded)
	}
}
