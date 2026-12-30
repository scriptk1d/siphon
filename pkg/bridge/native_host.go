// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package bridge

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/core"
	"github.com/scriptk1d/siphon/pkg/ipc"
)

// NativeHostName is the canonical reverse-DNS host identifier registered with browsers.
const NativeHostName = "io.github.scriptk1d.siphon"

// MaxNativeFrameBytes caps single WebExtension Native Messaging frames at 4 MiB.
const MaxNativeFrameBytes = 4 * 1024 * 1024

// ErrFrameTooLarge rejects malformed or oversized stdio frames from browser hosts.
var ErrFrameTooLarge = errors.New("bridge: native messaging frame exceeds 4 MiB safety limit")

// NativeBrowserMessage defines the JSON schema exchanged with extensions/webext.
type NativeBrowserMessage struct {
	Action    string            `json:"action"` // "ping" | "intercept" | "mirror" | "batch_grab" | "list"
	URL       string            `json:"url,omitempty"`
	URLs      []string          `json:"urls,omitempty"`
	FileName  string            `json:"file_name,omitempty"`
	Referer   string            `json:"referer,omitempty"`
	UserAgent string            `json:"user_agent,omitempty"`
	Cookie    string            `json:"cookie,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	MaxDepth  int               `json:"max_depth,omitempty"`
}

// ReadNativeFrame decodes a 32-bit little-endian length-prefixed JSON message from r.
func ReadNativeFrame(r io.Reader, dst any) error {
	var length uint32
	if err := binary.Read(r, binary.LittleEndian, &length); err != nil {
		return err
	}
	if length == 0 || length > MaxNativeFrameBytes {
		return fmt.Errorf("%w: %d bytes", ErrFrameTooLarge, length)
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}
	return json.Unmarshal(buf, dst)
}

// WriteNativeFrame encodes v as a 32-bit little-endian length-prefixed JSON message to w.
func WriteNativeFrame(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(raw) > MaxNativeFrameBytes {
		return ErrFrameTooLarge
	}
	if err := binary.Write(w, binary.LittleEndian, uint32(len(raw))); err != nil {
		return err
	}
	_, err = w.Write(raw)
	return err
}

// ServeNativeHostLoop processes browser Native Messaging frames over r/w and routes them to ipcClient.
func ServeNativeHostLoop(r io.Reader, w io.Writer, ipcClient *ipc.Client) error {
	for {
		var msg NativeBrowserMessage
		err := ReadNativeFrame(r, &msg)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}

		reply := dispatchBrowserMessage(msg, ipcClient)
		if wErr := WriteNativeFrame(w, reply); wErr != nil {
			return wErr
		}
	}
}

func dispatchBrowserMessage(msg NativeBrowserMessage, cl *ipc.Client) map[string]any {
	// Atomically hand off any browser session cookies/headers before submitting transfers.
	if msg.Cookie != "" || msg.Referer != "" || len(msg.Headers) > 0 {
		origin := msg.URL
		if origin == "" && len(msg.URLs) > 0 {
			origin = msg.URLs[0]
		}
		_ = cl.Call(ipc.MethodHandoffSession, authvault.EphemeralBrowserSession{
			OriginURL: origin,
			Referer:   msg.Referer,
			UserAgent: msg.UserAgent,
			Cookie:    msg.Cookie,
			Headers:   msg.Headers,
		}, nil)
	}

	switch msg.Action {
	case "ping":
		var pr ipc.PingResult
		if err := cl.Call(ipc.MethodPing, nil, &pr); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		return map[string]any{"ok": true, "status": pr}
	case "intercept":
		var snap core.TaskStatusSnapshot
		err := cl.Call(ipc.MethodSubmitTask, core.TaskSpec{
			URI:           msg.URL,
			FileName:      msg.FileName,
			EphemeralHdrs: msg.Headers,
		}, &snap)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		return map[string]any{"ok": true, "task": snap}
	case "mirror":
		var snap core.TaskStatusSnapshot
		err := cl.Call(ipc.MethodSubmitTask, core.TaskSpec{
			URI:           msg.URL,
			Protocol:      core.ProtocolSiteMirror,
			MaxDepth:      max(1, msg.MaxDepth),
			BundleArchive: true,
			EphemeralHdrs: msg.Headers,
		}, &snap)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		return map[string]any{"ok": true, "task": snap}
	case "batch_grab":
		submitted := 0
		for _, u := range msg.URLs {
			if strings.TrimSpace(u) == "" {
				continue
			}
			if cl.Call(ipc.MethodSubmitTask, core.TaskSpec{URI: u}, nil) == nil {
				submitted++
			}
		}
		return map[string]any{"ok": true, "submitted": submitted}
	case "list":
		var list []core.TaskStatusSnapshot
		if err := cl.Call(ipc.MethodListTasks, nil, &list); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		return map[string]any{"ok": true, "tasks": list}
	default:
		return map[string]any{"ok": false, "error": "unsupported action: " + msg.Action}
	}
}

// ParseSiphonURI parses custom scheme invocations such as `siphon://grab?url=https://...` or `siphon://mirror?url=...`.
func ParseSiphonURI(raw string) (core.TaskSpec, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "siphon") {
		return core.TaskSpec{}, errors.New("bridge: not a siphon:// URI")
	}
	target := u.Query().Get("url")
	if target == "" {
		return core.TaskSpec{}, errors.New("bridge: siphon:// URI missing url query parameter")
	}
	spec := core.TaskSpec{
		URI:      target,
		FileName: u.Query().Get("name"),
	}
	if strings.EqualFold(u.Host, "mirror") {
		spec.Protocol = core.ProtocolSiteMirror
		spec.BundleArchive = u.Query().Get("bundle") == "1"
	}
	return spec, nil
}

// WriteNativeHostManifests installs Chromium and Firefox Native Messaging manifests pointing to execPath.
func WriteNativeHostManifests(execPath, targetBaseDir string) ([]string, error) {
	if execPath == "" {
		var err error
		execPath, err = os.Executable()
		if err != nil {
			return nil, err
		}
	}
	absExec, err := filepath.Abs(execPath)
	if err != nil {
		return nil, err
	}

	var dirs []string
	if targetBaseDir != "" {
		dirs = []string{
			filepath.Join(targetBaseDir, "chromium"),
			filepath.Join(targetBaseDir, "firefox"),
		}
	} else {
		home, _ := os.UserHomeDir()
		switch runtime.GOOS {
		case "darwin":
			dirs = []string{
				filepath.Join(home, "Library/Application Support/Google/Chrome/NativeMessagingHosts"),
				filepath.Join(home, "Library/Application Support/Chromium/NativeMessagingHosts"),
				filepath.Join(home, "Library/Application Support/Mozilla/NativeMessagingHosts"),
			}
		case "linux":
			dirs = []string{
				filepath.Join(home, ".config/google-chrome/NativeMessagingHosts"),
				filepath.Join(home, ".config/chromium/NativeMessagingHosts"),
				filepath.Join(home, ".mozilla/native-messaging-hosts"),
			}
		default:
			dirs = []string{filepath.Join(ipc.RuntimeDir(), "native-host")}
		}
	}

	var written []string
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			continue
		}
		isFirefox := strings.Contains(strings.ToLower(dir), "mozilla") || strings.Contains(strings.ToLower(dir), "firefox")
		manifest := map[string]any{
			"name":        NativeHostName,
			"description": "Siphon High-Speed Transfer & Site Mirror Native Bridge",
			"path":        absExec,
			"type":        "stdio",
		}
		if isFirefox {
			manifest["allowed_extensions"] = []string{"siphon@scriptk1d.github.io"}
		} else {
			manifest["allowed_origins"] = []string{"chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/"}
		}
		raw, _ := json.MarshalIndent(manifest, "", "  ")
		outFile := filepath.Join(dir, NativeHostName+".json")
		if os.WriteFile(outFile, raw, 0o644) == nil {
			written = append(written, outFile)
		}
	}
	return written, nil
}
