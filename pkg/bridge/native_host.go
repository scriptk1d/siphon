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
	Action            string                `json:"action"` // "ping" | "intercept" | "mirror" | "batch_grab" | "list" | "get_config" | "set_config" | "report_sniffed" | "list_sniffed" | "clear_sniffed" | "activate"
	URL               string                `json:"url,omitempty"`
	URLs              []string              `json:"urls,omitempty"`
	FileName          string                `json:"file_name,omitempty"`
	Referer           string                `json:"referer,omitempty"`
	UserAgent         string                `json:"user_agent,omitempty"`
	Cookie            string                `json:"cookie,omitempty"`
	Headers           map[string]string     `json:"headers,omitempty"`
	MaxDepth          int                   `json:"max_depth,omitempty"`
	AutoIntercept     *bool                 `json:"auto_intercept,omitempty"`
	StreamSniff       *bool                 `json:"stream_sniff,omitempty"`
	MinInterceptBytes int64                 `json:"min_intercept_bytes,omitempty"`
	Resources         []ipc.SniffedResource `json:"resources,omitempty"`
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

func validateBrowserURL(raw string, allowMagnet bool) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return errors.New("bridge: empty URL")
	}
	if allowMagnet && strings.HasPrefix(strings.ToLower(s), "magnet:?") {
		return nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return errors.New("bridge: malformed URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return nil
	default:
		return fmt.Errorf("bridge: disallowed URL scheme %q", u.Scheme)
	}
}

func sanitizeBrowserHeaders(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		if strings.ContainsAny(k, "\r\n:") || strings.ContainsAny(v, "\r\n") {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "", "host", "content-length", "transfer-encoding", "connection", "upgrade", "proxy-authorization":
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isValidChromeExtID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < 'a' || id[i] > 'p' {
			return false
		}
	}
	return true
}

func dispatchBrowserMessage(msg NativeBrowserMessage, cl *ipc.Client) map[string]any {
	safeHeaders := sanitizeBrowserHeaders(msg.Headers)
	// Only hand off ephemeral browser session cookies/headers for explicit transfer actions on validated http(s) URLs.
	if (msg.Action == "intercept" || msg.Action == "mirror") && (msg.Cookie != "" || msg.Referer != "" || len(safeHeaders) > 0) {
		if validateBrowserURL(msg.URL, false) == nil {
			_ = cl.Call(ipc.MethodHandoffSession, authvault.EphemeralBrowserSession{
				OriginURL: msg.URL,
				Referer:   msg.Referer,
				UserAgent: msg.UserAgent,
				Cookie:    msg.Cookie,
				Headers:   safeHeaders,
			}, nil)
		}
	}

	switch msg.Action {
	case "ping":
		var pr ipc.PingResult
		if err := cl.Call(ipc.MethodPing, nil, &pr); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		return map[string]any{"ok": true, "status": pr}
	case "intercept":
		if err := validateBrowserURL(msg.URL, true); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		var snap core.TaskStatusSnapshot
		err := cl.Call(ipc.MethodSubmitTask, core.TaskSpec{
			URI:           strings.TrimSpace(msg.URL),
			FileName:      core.SanitizeFileName(msg.FileName, ""),
			EphemeralHdrs: safeHeaders,
		}, &snap)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		return map[string]any{"ok": true, "task": snap}
	case "mirror":
		if err := validateBrowserURL(msg.URL, false); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		var snap core.TaskStatusSnapshot
		err := cl.Call(ipc.MethodSubmitTask, core.TaskSpec{
			URI:           strings.TrimSpace(msg.URL),
			Protocol:      core.ProtocolSiteMirror,
			MaxDepth:      max(1, min(msg.MaxDepth, 5)),
			BundleArchive: true,
			EphemeralHdrs: safeHeaders,
		}, &snap)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		return map[string]any{"ok": true, "task": snap}
	case "batch_grab":
		submitted := 0
		for _, u := range msg.URLs {
			if validateBrowserURL(u, true) != nil {
				continue
			}
			if cl.Call(ipc.MethodSubmitTask, core.TaskSpec{URI: strings.TrimSpace(u)}, nil) == nil {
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
	case "get_config":
		var cfg ipc.CaptureConfig
		if err := cl.Call(ipc.MethodGetCaptureConfig, nil, &cfg); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		return map[string]any{"ok": true, "config": cfg}
	case "set_config":
		var cur ipc.CaptureConfig
		_ = cl.Call(ipc.MethodGetCaptureConfig, nil, &cur)
		if msg.AutoIntercept != nil {
			cur.AutoIntercept = *msg.AutoIntercept
		}
		if msg.StreamSniff != nil {
			cur.StreamSniff = *msg.StreamSniff
		}
		if msg.MinInterceptBytes > 0 {
			cur.MinInterceptBytes = msg.MinInterceptBytes
		}
		var out ipc.CaptureConfig
		if err := cl.Call(ipc.MethodSetCaptureConfig, cur, &out); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		return map[string]any{"ok": true, "config": out}
	case "report_sniffed":
		var res map[string]int
		err := cl.Call(ipc.MethodReportSniffed, map[string]any{"resources": msg.Resources}, &res)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		return map[string]any{"ok": true, "result": res}
	case "list_sniffed":
		var items []ipc.SniffedResource
		if err := cl.Call(ipc.MethodListSniffed, nil, &items); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		return map[string]any{"ok": true, "resources": items}
	case "clear_sniffed":
		var res map[string]int
		if err := cl.Call(ipc.MethodClearSniffed, nil, &res); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		return map[string]any{"ok": true, "result": res}
	case "activate":
		var act ipc.ActivateResult
		if err := cl.Call(ipc.MethodActivate, ipc.ActivatePayload{}, &act); err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		return map[string]any{"ok": true, "activate": act}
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
	if err := validateBrowserURL(target, !strings.EqualFold(u.Host, "mirror")); err != nil {
		return core.TaskSpec{}, err
	}
	spec := core.TaskSpec{
		URI:      strings.TrimSpace(target),
		FileName: core.SanitizeFileName(u.Query().Get("name"), ""),
	}
	if strings.EqualFold(u.Host, "mirror") {
		spec.Protocol = core.ProtocolSiteMirror
		spec.BundleArchive = u.Query().Get("bundle") == "1"
	}
	return spec, nil
}

// WriteNativeHostManifests installs Chromium and Firefox Native Messaging manifests pointing to execPath.
func WriteNativeHostManifests(execPath, targetBaseDir string) ([]string, error) {
	return WriteNativeHostManifestsWithExtID(execPath, targetBaseDir, "")
}

// WriteNativeHostManifestsWithExtID installs Chromium-family and Firefox Native Messaging manifests.
// When chromiumExtID is provided, it is included in allowed_origins so an unpacked local extension can connect.
func WriteNativeHostManifestsWithExtID(execPath, targetBaseDir, chromiumExtID string) ([]string, error) {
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
				filepath.Join(home, "Library/Application Support/Microsoft Edge/NativeMessagingHosts"),
				filepath.Join(home, "Library/Application Support/BraveSoftware/Brave-Browser/NativeMessagingHosts"),
				filepath.Join(home, "Library/Application Support/Mozilla/NativeMessagingHosts"),
			}
		case "linux":
			dirs = []string{
				filepath.Join(home, ".config/google-chrome/NativeMessagingHosts"),
				filepath.Join(home, ".config/chromium/NativeMessagingHosts"),
				filepath.Join(home, ".config/microsoft-edge/NativeMessagingHosts"),
				filepath.Join(home, ".config/BraveSoftware/Brave-Browser/NativeMessagingHosts"),
				filepath.Join(home, ".mozilla/native-messaging-hosts"),
			}
		default:
			dirs = []string{
				filepath.Join(ipc.RuntimeDir(), "native-host", "chromium"),
				filepath.Join(ipc.RuntimeDir(), "native-host", "firefox"),
			}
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
			origins := []string{"chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/"}
			rawID := strings.TrimSpace(chromiumExtID)
			rawID = strings.TrimPrefix(rawID, "chrome-extension://")
			rawID = strings.Trim(rawID, "/")
			if isValidChromeExtID(rawID) {
				origins = []string{"chrome-extension://" + rawID + "/"}
			}
			manifest["allowed_origins"] = origins
		}
		raw, _ := json.MarshalIndent(manifest, "", "  ")
		outFile := filepath.Join(dir, NativeHostName+".json")
		if os.WriteFile(outFile, raw, 0o644) == nil {
			written = append(written, outFile)
			if runtime.GOOS == "windows" && targetBaseDir == "" {
				if isFirefox {
					registerWindowsNativeHostRegistry("", outFile)
				} else {
					registerWindowsNativeHostRegistry(outFile, "")
				}
			}
		}
	}
	return written, nil
}
