// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package ipc

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"strings"
	"time"

	"github.com/scriptk1d/siphon/pkg/core"
)

// Additional IPC method names for single-instance activation and browser capture / sniffing.
const (
	MethodActivate         = "system.activate"
	MethodGetCaptureConfig = "capture.get_config"
	MethodSetCaptureConfig = "capture.set_config"
	MethodReportSniffed    = "capture.report_sniffed"
	MethodListSniffed      = "capture.list_sniffed"
	MethodClearSniffed     = "capture.clear_sniffed"
)

// maxSniffedResources bounds the in-memory ring of browser-sniffed webpage resources.
const maxSniffedResources = 200

// ActivatePayload wakes an existing GUI instance and optionally forwards startup URIs.
type ActivatePayload struct {
	URIs       []string `json:"uris,omitempty"`
	OpenDialog bool     `json:"open_dialog,omitempty"`
}

// ActivateResult reports whether a running GUI instance was woken and how many URIs were queued.
type ActivateResult struct {
	Activated      bool `json:"activated"`
	HasGUI         bool `json:"has_gui"`
	SubmittedTasks int  `json:"submitted_tasks,omitempty"`
}

// CaptureConfig controls browser download interception and webpage resource sniffing.
type CaptureConfig struct {
	AutoIntercept     bool     `json:"auto_intercept"`
	StreamSniff       bool     `json:"stream_sniff"`
	MinInterceptBytes int64    `json:"min_intercept_bytes"`
	ExcludeExtensions []string `json:"exclude_extensions,omitempty"`
}

// DefaultCaptureConfig returns sensible browser interception and sniffing defaults.
func DefaultCaptureConfig() CaptureConfig {
	return CaptureConfig{
		AutoIntercept:     true,
		StreamSniff:       true,
		MinInterceptBytes: 1024 * 1024, // 1 MiB
	}
}

// SniffedResource describes a media stream, video, audio, or file detected on a webpage by the browser extension.
type SniffedResource struct {
	ID         string            `json:"id"`
	URL        string            `json:"url"`
	PageURL    string            `json:"page_url,omitempty"`
	PageTitle  string            `json:"page_title,omitempty"`
	FileName   string            `json:"file_name,omitempty"`
	MimeType   string            `json:"mime_type,omitempty"`
	Kind       string            `json:"kind"` // "stream" | "video" | "audio" | "archive" | "document" | "other"
	SizeBytes  int64             `json:"size_bytes,omitempty"`
	Referer    string            `json:"referer,omitempty"`
	UserAgent  string            `json:"user_agent,omitempty"`
	Cookie     string            `json:"cookie,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	DetectedAt time.Time         `json:"detected_at"`
}

func sniffResourceID(rawURL string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(rawURL)))
	return "snf_" + hex.EncodeToString(sum[:6])
}

// SetActivateHandler registers the callback invoked when a secondary Siphon launch wakes this instance.
func (s *Server) SetActivateHandler(fn func(ActivatePayload)) {
	s.mu.Lock()
	s.onActivate = fn
	s.hasGUI = fn != nil
	s.mu.Unlock()
}

// SetSniffedHandler registers a callback invoked whenever new webpage resources are reported by the browser extension.
func (s *Server) SetSniffedHandler(fn func()) {
	s.mu.Lock()
	s.onSniffed = fn
	s.mu.Unlock()
}

// SetCaptureConfig updates the live browser capture configuration served over IPC.
func (s *Server) SetCaptureConfig(cfg CaptureConfig) {
	if cfg.MinInterceptBytes < 0 {
		cfg.MinInterceptBytes = 0
	}
	s.mu.Lock()
	s.captureCfg = cfg
	s.mu.Unlock()
}

// CaptureConfig returns the current browser capture configuration.
func (s *Server) CaptureConfig() CaptureConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.captureCfg
}

// RecordSniffedResources merges newly detected browser resources into the deduplicated store (newest first).
func (s *Server) RecordSniffedResources(items []SniffedResource) int {
	if len(items) == 0 {
		return 0
	}
	now := time.Now().UTC()
	added := 0

	s.mu.Lock()
	for _, it := range items {
		u := strings.TrimSpace(it.URL)
		parsed, pErr := url.Parse(u)
		if pErr != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			continue
		}
		it.URL = u
		if it.FileName != "" {
			it.FileName = core.SanitizeFileName(it.FileName, "")
		}
		// Never retain raw cookies or authorization headers inside passive sniffed history.
		it.Cookie = ""
		if len(it.Headers) > 0 {
			cleaned := make(map[string]string, len(it.Headers))
			for k, v := range it.Headers {
				lk := strings.ToLower(strings.TrimSpace(k))
				if lk == "cookie" || lk == "authorization" || lk == "proxy-authorization" || strings.ContainsAny(k+v, "\r\n") {
					continue
				}
				cleaned[k] = v
			}
			it.Headers = cleaned
		}
		if it.ID == "" {
			it.ID = sniffResourceID(u)
		}
		if it.Kind == "" {
			it.Kind = "other"
		}
		if it.DetectedAt.IsZero() {
			it.DetectedAt = now
		}

		// Deduplicate by URL, moving updated entry to the front.
		foundIdx := -1
		for i := range s.sniffed {
			if s.sniffed[i].URL == u {
				foundIdx = i
				break
			}
		}
		if foundIdx >= 0 {
			if it.SizeBytes == 0 {
				it.SizeBytes = s.sniffed[foundIdx].SizeBytes
			}
			if it.FileName == "" {
				it.FileName = s.sniffed[foundIdx].FileName
			}
			s.sniffed = append(s.sniffed[:foundIdx], s.sniffed[foundIdx+1:]...)
		} else {
			added++
		}
		s.sniffed = append([]SniffedResource{it}, s.sniffed...)
	}
	if len(s.sniffed) > maxSniffedResources {
		s.sniffed = s.sniffed[:maxSniffedResources]
	}
	cb := s.onSniffed
	s.mu.Unlock()

	if cb != nil {
		cb()
	}
	return added
}

// ListSniffedResources returns a snapshot of recently sniffed webpage resources (newest first).
func (s *Server) ListSniffedResources() []SniffedResource {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SniffedResource, len(s.sniffed))
	copy(out, s.sniffed)
	return out
}

// ClearSniffedResources empties the in-memory sniffed resource list.
func (s *Server) ClearSniffedResources() int {
	s.mu.Lock()
	n := len(s.sniffed)
	s.sniffed = nil
	cb := s.onSniffed
	s.mu.Unlock()
	if cb != nil {
		cb()
	}
	return n
}
