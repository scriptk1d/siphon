// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package authvault

import (
	"net/http"
	"testing"
)

func TestDynamicProxyValidationAndRouting(t *testing.T) {
	v, err := NewVault("")
	if err != nil {
		t.Fatalf("NewVault: %v", err)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://releases.example.com/sdk.tar.zst", nil)
	proxyFn := TransportProxy(v)

	// 1. Custom SOCKS5 proxy
	if err := v.SetProxy(ProxyModeCustom, "socks5://127.0.0.1:1080"); err != nil {
		t.Fatalf("SetProxy socks5: %v", err)
	}
	u, err := proxyFn(req)
	if err != nil || u == nil || u.String() != "socks5://127.0.0.1:1080" {
		t.Fatalf("expected socks5://127.0.0.1:1080, got u=%v err=%v", u, err)
	}

	// 2. Direct mode bypasses proxy
	if err := v.SetProxy(ProxyModeDirect, "socks5://127.0.0.1:1080"); err != nil {
		t.Fatalf("SetProxy direct: %v", err)
	}
	u, err = proxyFn(req)
	if err != nil || u != nil {
		t.Fatalf("expected nil proxy in direct mode, got u=%v err=%v", u, err)
	}

	// 3. Invalid scheme rejected cleanly
	if err := v.SetProxy(ProxyModeCustom, "ftp://127.0.0.1:21"); err == nil {
		t.Fatal("expected ftp:// proxy scheme to be rejected")
	}
}
