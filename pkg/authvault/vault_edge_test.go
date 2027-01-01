// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package authvault

import (
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func TestVaultPersistenceAndCorruptFileRecovery(t *testing.T) {
	dir := t.TempDir()
	v, err := NewVault(dir)
	if err != nil {
		t.Fatalf("NewVault: %v", err)
	}

	var calls atomic.Int32
	unsub := v.Subscribe(func() { calls.Add(1) })

	rule := v.AddRule(DomainCredentialRule{
		Label:    "CDN",
		HostGlob: "*.example.com",
		Scheme:   SchemeBearer,
		Secret:   "secret-token-123",
	})
	if rule.ID == "" {
		t.Fatal("expected generated rule ID")
	}
	if calls.Load() == 0 {
		t.Fatal("expected subscriber callback on AddRule")
	}

	// Reload from disk and verify rule persisted.
	v2, err := NewVault(dir)
	if err != nil {
		t.Fatalf("reload NewVault: %v", err)
	}
	rules := v2.ListRules()
	if len(rules) != 1 || rules[0].ID != rule.ID || rules[0].Secret != "secret-token-123" {
		t.Fatalf("reloaded rules mismatch: %+v", rules)
	}

	// Unsubscribe stops notifications.
	before := calls.Load()
	unsub()
	if !v.RemoveRule(rule.ID) {
		t.Fatal("expected RemoveRule true")
	}
	if v.RemoveRule("nonexistent") {
		t.Fatal("expected RemoveRule false for nonexistent ID")
	}
	if calls.Load() != before {
		t.Fatal("expected no callbacks after unsubscribe")
	}

	// Corrupt vault.json must not crash NewVault.
	corruptDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(corruptDir, "vault.json"), []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	v3, err := NewVault(corruptDir)
	if err != nil {
		t.Fatalf("NewVault with corrupt file should recover: %v", err)
	}
	if len(v3.ListRules()) != 0 {
		t.Fatalf("expected empty rules after corrupt load, got %d", len(v3.ListRules()))
	}
}

func TestVaultHostGlobAndDecorateAllSchemes(t *testing.T) {
	v, err := NewVault(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Nil request must be a safe no-op.
	v.DecorateRequest(nil, "", nil)

	bearerRule := v.AddRule(DomainCredentialRule{
		Label:    "Docs",
		HostGlob: "*.example.org",
		Scheme:   SchemeBearer,
		Secret:   "rule-bearer",
	})
	basicRule := v.AddRule(DomainCredentialRule{
		Label:    "Basic",
		HostGlob: "basic.example.net",
		Scheme:   SchemeBasic,
		Username: "alice",
		Secret:   "pw",
	})
	hdrRule := v.AddRule(DomainCredentialRule{
		Label:      "Header",
		HostGlob:   "hdr.example.net",
		Scheme:     SchemeCustomHeader,
		HeaderName: "X-API-Key",
		Secret:     "k-123",
	})
	v.AddRule(DomainCredentialRule{
		Label:    "Cookie",
		HostGlob: "ck.example.net",
		Scheme:   SchemeCookie,
		Secret:   "token=xyz",
	})
	v.HandoffSession(EphemeralBrowserSession{
		Host:   "dl.example.org",
		Cookie: "sid=abc",
	})
	if len(v.ListSessions()) != 1 {
		t.Fatalf("expected 1 session, got %d", len(v.ListSessions()))
	}

	req, _ := http.NewRequest(http.MethodGet, "https://dl.example.org/file.bin", nil)
	v.DecorateRequest(req, "", map[string]string{"X-Task": "from-task"})
	if req.Header.Get("Authorization") != "Bearer rule-bearer" {
		t.Fatalf("unexpected Authorization header: %q", req.Header.Get("Authorization"))
	}
	if req.Header.Get("X-Task") != "from-task" {
		t.Fatalf("expected task header applied, got %q", req.Header.Get("X-Task"))
	}
	if req.Header.Get("Cookie") != "sid=abc" {
		t.Fatalf("unexpected Cookie header: %q", req.Header.Get("Cookie"))
	}

	// Explicit profileID applies even for a different host.
	req2, _ := http.NewRequest(http.MethodGet, "https://other.invalid/file.bin", nil)
	v.DecorateRequest(req2, bearerRule.ID, nil)
	if req2.Header.Get("Authorization") != "Bearer rule-bearer" {
		t.Fatalf("expected profileID decoration, got %q", req2.Header.Get("Authorization"))
	}
	req3, _ := http.NewRequest(http.MethodGet, "https://basic.example.net/a", nil)
	v.DecorateRequest(req3, basicRule.ID, nil)
	if u, p, ok := req3.BasicAuth(); !ok || u != "alice" || p != "pw" {
		t.Fatalf("unexpected basic auth: (%q,%q,%v)", u, p, ok)
	}
	req4, _ := http.NewRequest(http.MethodGet, "https://hdr.example.net/a", nil)
	v.DecorateRequest(req4, hdrRule.ID, nil)
	if req4.Header.Get("X-API-Key") != "k-123" {
		t.Fatalf("unexpected custom header: %q", req4.Header.Get("X-API-Key"))
	}
	req5, _ := http.NewRequest(http.MethodGet, "https://ck.example.net/a", nil)
	v.DecorateRequest(req5, "", nil)
	if req5.Header.Get("Cookie") != "token=xyz" {
		t.Fatalf("unexpected cookie rule header: %q", req5.Header.Get("Cookie"))
	}

	v.ClearSessions()
	if len(v.ListSessions()) != 0 {
		t.Fatal("expected sessions cleared")
	}

	if !hostMatchesGlob("*.example.com", "cdn.example.com") {
		t.Fatal("expected wildcard match")
	}
	if !hostMatchesGlob("Example.COM", "example.com") {
		t.Fatal("expected case-insensitive exact match")
	}
	if hostMatchesGlob("*.example.com", "evil-example.com") {
		t.Fatal("wildcard must not match suffix spoof")
	}
}

func TestVaultConcurrentAccessAndProxyValidation(t *testing.T) {
	v, err := NewVault(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				r := v.AddRule(DomainCredentialRule{HostGlob: "cdn.test", Scheme: SchemeBearer, Secret: "t"})
				_ = v.ListRules()
				v.RemoveRule(r.ID)
			}
		}()
	}
	wg.Wait()

	if _, err := ValidateProxyURL("ftp://proxy.local:21"); err == nil {
		t.Fatal("expected unsupported proxy scheme rejected")
	}
	if _, err := ValidateProxyURL(""); err == nil {
		t.Fatal("expected empty proxy URL rejected")
	}
	if err := v.SetProxy("custom", "http://127.0.0.1:8080"); err != nil {
		t.Fatalf("SetProxy custom: %v", err)
	}
	mode, raw := v.ProxyConfig()
	if mode != "custom" || raw != "http://127.0.0.1:8080" {
		t.Fatalf("ProxyConfig = (%q, %q)", mode, raw)
	}
	fn := TransportProxy(v)
	req, _ := http.NewRequest(http.MethodGet, "https://example.com", nil)
	pu, err := fn(req)
	if err != nil || pu == nil || pu.Host != "127.0.0.1:8080" {
		t.Fatalf("TransportProxy = (%v, %v)", pu, err)
	}
}
