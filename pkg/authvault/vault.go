// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package authvault

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// AuthScheme identifies the authentication mechanism bound to a domain/path rule.
type AuthScheme string

const (
	SchemeBasic         AuthScheme = "basic"
	SchemeBearer        AuthScheme = "bearer"
	SchemeCookie        AuthScheme = "cookie"
	SchemeCustomHeader  AuthScheme = "header"
	SchemeOAuth2Refresh AuthScheme = "oauth2-refresh"
	SchemeS3SigV4       AuthScheme = "s3-sigv4"
	SchemeMutualTLS     AuthScheme = "mtls"
)

// EphemeralBrowserSession captures transient authenticated context handed off by the WebExtension
// at the exact moment a protected resource transfer is intercepted.
type EphemeralBrowserSession struct {
	ID        string            `json:"id"`
	OriginURL string            `json:"origin_url"`
	Host      string            `json:"host"`
	Referer   string            `json:"referer,omitempty"`
	UserAgent string            `json:"user_agent,omitempty"`
	Cookie    string            `json:"cookie,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Captured  time.Time         `json:"captured"`
}

// DomainCredentialRule defines a reusable persisted authentication policy scoped by host and path prefix.
type DomainCredentialRule struct {
	ID         string     `json:"id"`
	Label      string     `json:"label"`
	HostGlob   string     `json:"host_glob"`
	PathPrefix string     `json:"path_prefix"`
	Scheme     AuthScheme `json:"scheme"`
	Username   string     `json:"username,omitempty"`
	Secret     string     `json:"secret,omitempty"`
	HeaderName string     `json:"header_name,omitempty"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// Vault manages persisted domain credential rules and ephemeral browser session handoffs.
type Vault struct {
	mu        sync.RWMutex
	storeFile string
	rules     []DomainCredentialRule
	sessions  []EphemeralBrowserSession
}

// NewVault loads or initializes an authentication vault stored in storeDir.
func NewVault(storeDir string) (*Vault, error) {
	v := &Vault{}
	if storeDir != "" {
		if err := os.MkdirAll(storeDir, 0o700); err != nil {
			return nil, err
		}
		v.storeFile = filepath.Join(storeDir, "auth_vault.json")
		v.load()
	}
	return v, nil
}

func genID(prefix string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

// AddRule inserts or updates a persisted domain credential rule.
func (v *Vault) AddRule(rule DomainCredentialRule) DomainCredentialRule {
	v.mu.Lock()
	defer v.mu.Unlock()
	if rule.ID == "" {
		rule.ID = genID("cred")
	}
	rule.HostGlob = strings.ToLower(strings.TrimSpace(rule.HostGlob))
	if rule.PathPrefix == "" {
		rule.PathPrefix = "/"
	}
	rule.UpdatedAt = time.Now()

	replaced := false
	for i := range v.rules {
		if v.rules[i].ID == rule.ID {
			v.rules[i] = rule
			replaced = true
			break
		}
	}
	if !replaced {
		v.rules = append(v.rules, rule)
	}
	v.saveLocked()
	return rule
}

// RemoveRule deletes a credential rule by ID.
func (v *Vault) RemoveRule(id string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	for i := range v.rules {
		if v.rules[i].ID == id {
			v.rules = append(v.rules[:i], v.rules[i+1:]...)
			v.saveLocked()
			return true
		}
	}
	return false
}

// ListRules returns a snapshot of all configured credential rules.
func (v *Vault) ListRules() []DomainCredentialRule {
	v.mu.RLock()
	defer v.mu.RUnlock()
	out := make([]DomainCredentialRule, len(v.rules))
	copy(out, v.rules)
	return out
}

// HandoffSession stores an atomic browser session snapshot captured during download interception.
func (v *Vault) HandoffSession(sess EphemeralBrowserSession) EphemeralBrowserSession {
	v.mu.Lock()
	defer v.mu.Unlock()
	if sess.ID == "" {
		sess.ID = genID("sess")
	}
	if sess.Host == "" && sess.OriginURL != "" {
		if u, err := url.Parse(sess.OriginURL); err == nil {
			sess.Host = strings.ToLower(u.Hostname())
		}
	} else {
		sess.Host = strings.ToLower(sess.Host)
	}
	if sess.Captured.IsZero() {
		sess.Captured = time.Now()
	}
	// Replace older session for the same host to keep freshest cookies.
	filtered := v.sessions[:0]
	for _, existing := range v.sessions {
		if existing.Host != sess.Host || sess.Host == "" {
			filtered = append(filtered, existing)
		}
	}
	v.sessions = append(filtered, sess)
	return sess
}

// ListSessions returns active inherited browser sessions.
func (v *Vault) ListSessions() []EphemeralBrowserSession {
	v.mu.RLock()
	defer v.mu.RUnlock()
	out := make([]EphemeralBrowserSession, len(v.sessions))
	copy(out, v.sessions)
	return out
}

func hostMatchesGlob(pattern, host string) bool {
	pattern = strings.ToLower(strings.TrimSpace(pattern))
	host = strings.ToLower(strings.TrimSpace(host))
	if pattern == "" || pattern == "*" || pattern == host {
		return true
	}
	if strings.HasPrefix(pattern, "*.") {
		suffix := pattern[1:] // ".example.com"
		return strings.HasSuffix(host, suffix) || host == pattern[2:]
	}
	ok, _ := path.Match(pattern, host)
	return ok
}

// DecorateRequest injects matching vault credentials, inherited browser cookies, and per-task ephemeral headers.
func (v *Vault) DecorateRequest(req *http.Request, profileID string, taskHeaders map[string]string) {
	if req == nil || req.URL == nil {
		return
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "Siphon/0.1")
	}
	if v != nil {
		host := strings.ToLower(req.URL.Hostname())
		reqPath := req.URL.Path
		if reqPath == "" {
			reqPath = "/"
		}

		v.mu.RLock()
		// 1. Apply matching persisted domain credential rule
		for _, r := range v.rules {
			match := (profileID != "" && r.ID == profileID) ||
				(profileID == "" && hostMatchesGlob(r.HostGlob, host) && strings.HasPrefix(reqPath, r.PathPrefix))
			if !match {
				continue
			}
			switch r.Scheme {
			case SchemeBasic:
				tok := base64.StdEncoding.EncodeToString([]byte(r.Username + ":" + r.Secret))
				req.Header.Set("Authorization", "Basic "+tok)
			case SchemeBearer, SchemeOAuth2Refresh:
				req.Header.Set("Authorization", "Bearer "+r.Secret)
			case SchemeCookie:
				req.Header.Set("Cookie", r.Secret)
			case SchemeCustomHeader:
				if r.HeaderName != "" {
					req.Header.Set(r.HeaderName, r.Secret)
				}
			}
			break
		}

		// 2. Apply inherited browser session for matching host
		for i := len(v.sessions) - 1; i >= 0; i-- {
			s := v.sessions[i]
			if s.Host != "" && hostMatchesGlob(s.Host, host) {
				if s.Cookie != "" && req.Header.Get("Cookie") == "" {
					req.Header.Set("Cookie", s.Cookie)
				}
				if s.Referer != "" && req.Header.Get("Referer") == "" {
					req.Header.Set("Referer", s.Referer)
				}
				if s.UserAgent != "" {
					req.Header.Set("User-Agent", s.UserAgent)
				}
				for hk, hv := range s.Headers {
					if req.Header.Get(hk) == "" {
						req.Header.Set(hk, hv)
					}
				}
				break
			}
		}
		v.mu.RUnlock()
	}

	// 3. Explicit per-task headers take highest priority
	for hk, hv := range taskHeaders {
		if strings.TrimSpace(hk) != "" {
			req.Header.Set(hk, hv)
		}
	}
}

func (v *Vault) saveLocked() {
	if v.storeFile == "" {
		return
	}
	raw, err := json.MarshalIndent(v.rules, "", "  ")
	if err != nil {
		return
	}
	tmp := v.storeFile + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		_ = os.Rename(tmp, v.storeFile)
	}
}

func (v *Vault) load() {
	if v.storeFile == "" {
		return
	}
	raw, err := os.ReadFile(v.storeFile)
	if err != nil {
		return
	}
	_ = json.Unmarshal(raw, &v.rules)
}
