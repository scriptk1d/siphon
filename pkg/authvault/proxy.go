// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package authvault

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// ProxyMode controls how outbound HTTP/HTTPS/SOCKS5 connections are routed.
const (
	ProxyModeSystem = "system" // Use OS/environment HTTP_PROXY, HTTPS_PROXY, NO_PROXY (default)
	ProxyModeDirect = "direct" // Connect directly, bypassing environment proxies
	ProxyModeCustom = "custom" // Route via user-configured HTTP, HTTPS, SOCKS5, or SOCKS5H proxy URL
)

// ValidateProxyURL checks that raw is a valid http, https, socks5, or socks5h proxy endpoint.
func ValidateProxyURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("proxy URL is empty")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return nil, errors.New("proxy URL must include scheme and host:port (e.g. http://127.0.0.1:7890 or socks5://127.0.0.1:1080)")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return u, nil
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q (use http, https, socks5, or socks5h)", u.Scheme)
	}
}

// SetProxy updates the live outbound proxy configuration for all transport drivers bound to Vault.
func (v *Vault) SetProxy(mode, customURL string) error {
	normMode := strings.ToLower(strings.TrimSpace(mode))
	switch normMode {
	case "", ProxyModeSystem:
		normMode = ProxyModeSystem
	case ProxyModeDirect:
	case ProxyModeCustom:
		parsed, err := ValidateProxyURL(customURL)
		if err != nil {
			return err
		}
		v.mu.Lock()
		v.proxyMode = ProxyModeCustom
		v.proxyRaw = strings.TrimSpace(customURL)
		v.proxyParsed = parsed
		v.mu.Unlock()
		return nil
	default:
		return fmt.Errorf("unknown proxy mode %q", mode)
	}

	v.mu.Lock()
	v.proxyMode = normMode
	v.proxyRaw = strings.TrimSpace(customURL)
	if normMode != ProxyModeCustom {
		v.proxyParsed = nil
	}
	v.mu.Unlock()
	return nil
}

// ProxyConfig returns the current proxy mode ("system" | "direct" | "custom") and custom URL string.
func (v *Vault) ProxyConfig() (mode, customURL string) {
	if v == nil {
		return ProxyModeSystem, ""
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	m := v.proxyMode
	if m == "" {
		m = ProxyModeSystem
	}
	return m, v.proxyRaw
}

// TransportProxy returns an http.Transport-compatible Proxy callback reflecting live Vault proxy settings.
func TransportProxy(v *Vault) func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		if v == nil {
			return http.ProxyFromEnvironment(req)
		}
		v.mu.RLock()
		mode := v.proxyMode
		var custom *url.URL
		if v.proxyParsed != nil {
			cp := *v.proxyParsed
			custom = &cp
		}
		v.mu.RUnlock()

		switch mode {
		case ProxyModeDirect:
			return nil, nil
		case ProxyModeCustom:
			if custom != nil {
				return custom, nil
			}
			return http.ProxyFromEnvironment(req)
		default:
			return http.ProxyFromEnvironment(req)
		}
	}
}
