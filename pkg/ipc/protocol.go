// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package ipc

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/bittorrent"
	"github.com/scriptk1d/siphon/pkg/core"
)

// RPC method names exposed over the authenticated local IPC bus.
const (
	MethodPing           = "system.ping"
	MethodSubmitTask     = "task.submit"
	MethodListTasks      = "task.list"
	MethodTaskControl    = "task.control"
	MethodClearCompleted = "task.clear_completed"
	MethodInspectTorrent = "torrent.inspect"
	MethodListAuth       = "auth.list"
	MethodAddAuth        = "auth.add"
	MethodRemoveAuth     = "auth.remove"
	MethodHandoffSession = "auth.handoff_session"
	MethodSetSpeedLimit  = "config.set_speed_limit"
)

// maxUnixSocketPathLen stays safely below macOS/BSD sockaddr_un.sun_path (104 bytes).
const maxUnixSocketPathLen = 90

// RequestEnvelope carries an authenticated local RPC call.
type RequestEnvelope struct {
	ID      string          `json:"id"`
	Token   string          `json:"token"`
	Method  string          `json:"method"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// ResponseEnvelope carries a structured reply or error from the active local instance.
type ResponseEnvelope struct {
	ID     string          `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// TaskControlPayload requests pause, resume, cancel, or remove on a task ID.
type TaskControlPayload struct {
	ID          string `json:"id"`
	Action      string `json:"action"` // "pause" | "resume" | "cancel" | "remove"
	DeleteFiles bool   `json:"delete_files,omitempty"`
}

// PingResult reports active daemon health and aggregate throughput.
type PingResult struct {
	Version       string `json:"version"`
	HasGUI        bool   `json:"has_gui"`
	ActiveTasks   int    `json:"active_tasks"`
	Completed     int    `json:"completed"`
	TotalSpeedBPS int64  `json:"total_speed_bps"`
	LimitBPS      int64  `json:"limit_bps"`
}

// RuntimeDir returns the per-user state and IPC directory for siphon.
func RuntimeDir() string {
	if custom := strings.TrimSpace(os.Getenv("SIPHON_HOME")); custom != "" {
		return custom
	}
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "siphon")
	}
	return filepath.Join(os.TempDir(), "siphon-runtime")
}

// DefaultEndpoint returns the local Unix socket path (or loopback TCP marker file on Windows).
func DefaultEndpoint() string {
	base := RuntimeDir()
	if runtime.GOOS == "windows" {
		return filepath.Join(base, "control.tcp")
	}
	return filepath.Join(base, "control.sock")
}

func tokenPathFor(endpoint string) string {
	return filepath.Join(filepath.Dir(endpoint), "rpc.token")
}

func shortUnixSocketFor(endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	var dir string
	if xdg := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdg != "" && len(xdg) < 60 {
		dir = filepath.Join(xdg, "siphon")
	} else {
		dir = filepath.Join("/tmp", fmt.Sprintf("siphon-%d", os.Getuid()))
	}
	if fi, err := os.Lstat(dir); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		// Refuse symlinked runtime directory to prevent local socket redirection attacks.
		dir = filepath.Join(os.TempDir(), fmt.Sprintf("siphon-%d-%s", os.Getuid(), hex.EncodeToString(sum[:4])))
	}
	_ = os.MkdirAll(dir, 0o700)
	_ = os.Chmod(dir, 0o700)
	return filepath.Join(dir, hex.EncodeToString(sum[:6])+".sock")
}

// Server hosts the local authenticated single-instance IPC control plane.
type Server struct {
	endpoint   string
	realSocket string
	token      string
	version    string
	mgr        *core.Manager
	vault      *authvault.Vault
	bt         *bittorrent.Driver
	ln         net.Listener
	connSem    chan struct{}
	mu         sync.Mutex
	hasGUI     bool
	onActivate func(ActivatePayload)
	onSniffed  func()
	captureCfg CaptureConfig
	sniffed    []SniffedResource
}

// NewServer binds the local IPC socket and writes the 0600 authentication token.
// On macOS/BSD where deep temporary paths exceed sockaddr_un.sun_path (104 bytes), NewServer
// transparently binds a short /tmp/siphon-<hash>.sock (0600) and stores a pointer in endpoint.
func NewServer(endpoint string, mgr *core.Manager, vault *authvault.Vault, bt *bittorrent.Driver) (*Server, error) {
	if endpoint == "" {
		endpoint = DefaultEndpoint()
	}
	if err := os.MkdirAll(filepath.Dir(endpoint), 0o700); err != nil {
		return nil, err
	}

	if cl := NewClient(endpoint); cl.Ping() == nil {
		return nil, errors.New("ipc: another siphon instance is already listening")
	}

	var rawTok [24]byte
	_, _ = rand.Read(rawTok[:])
	tok := hex.EncodeToString(rawTok[:])

	var (
		ln         net.Listener
		realSocket string
		err        error
	)
	if runtime.GOOS == "windows" {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err == nil {
			_ = core.WriteFileAtomic(endpoint, []byte("tcp://"+ln.Addr().String()), 0o600)
		}
	} else if len(endpoint) > maxUnixSocketPathLen {
		realSocket = shortUnixSocketFor(endpoint)
		_ = os.Remove(realSocket)
		ln, err = net.Listen("unix", realSocket)
		if err == nil {
			_ = os.Chmod(realSocket, 0o600)
			_ = os.Remove(endpoint)
			_ = core.WriteFileAtomic(endpoint, []byte("unix://"+realSocket), 0o600)
		} else {
			// Ultimate fallback to loopback TCP if /tmp Unix sockets are restricted.
			realSocket = ""
			ln, err = net.Listen("tcp", "127.0.0.1:0")
			if err == nil {
				_ = os.Remove(endpoint)
				_ = core.WriteFileAtomic(endpoint, []byte("tcp://"+ln.Addr().String()), 0o600)
			}
		}
	} else {
		_ = os.Remove(endpoint)
		ln, err = net.Listen("unix", endpoint)
		if err == nil {
			realSocket = endpoint
			_ = os.Chmod(endpoint, 0o600)
		}
	}
	if err != nil {
		return nil, err
	}
	if err := core.WriteFileAtomic(tokenPathFor(endpoint), []byte(tok), 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}

	return &Server{
		endpoint:   endpoint,
		realSocket: realSocket,
		token:      tok,
		version:    "0.1.11",
		mgr:        mgr,
		vault:      vault,
		bt:         bt,
		ln:         ln,
		connSem:    make(chan struct{}, 32),
		captureCfg: DefaultCaptureConfig(),
	}, nil
}

// SetVersion sets the semantic version reported by system.ping.
func (s *Server) SetVersion(v string) {
	if v != "" {
		s.version = v
	}
}

// Serve accepts incoming local IPC connections until ctx is canceled or Close is called.
func (s *Server) Serve(ctx context.Context) error {
	go func() {
		<-ctx.Done()
		_ = s.Close()
	}()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			continue
		}
		select {
		case s.connSem <- struct{}{}:
			go func(c net.Conn) {
				defer func() { <-s.connSem }()
				s.handleConn(c)
			}(conn)
		default:
			_ = conn.Close()
		}
	}
}

// Close shuts down the listener and removes socket and pointer files.
func (s *Server) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return nil
	}
	err := s.ln.Close()
	if s.realSocket != "" {
		_ = os.Remove(s.realSocket)
	}
	if runtime.GOOS != "windows" {
		_ = os.Remove(s.endpoint)
	}
	return err
}

func (s *Server) handleConn(conn net.Conn) {
	defer conn.Close()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	enc := json.NewEncoder(conn)

	_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	for sc.Scan() {
		_ = conn.SetReadDeadline(time.Now().Add(30 * time.Second))
		var req RequestEnvelope
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			_ = enc.Encode(ResponseEnvelope{OK: false, Error: "malformed request JSON"})
			continue
		}
		if subtle.ConstantTimeCompare([]byte(req.Token), []byte(s.token)) != 1 {
			_ = enc.Encode(ResponseEnvelope{ID: req.ID, OK: false, Error: "unauthorized local IPC token"})
			return
		}
		res, err := s.dispatch(req.Method, req.Payload)
		if err != nil {
			_ = enc.Encode(ResponseEnvelope{ID: req.ID, OK: false, Error: err.Error()})
			continue
		}
		rawRes, _ := json.Marshal(res)
		_ = enc.Encode(ResponseEnvelope{ID: req.ID, OK: true, Result: rawRes})
	}
}

func (s *Server) dispatch(method string, payload json.RawMessage) (any, error) {
	switch method {
	case MethodPing:
		var (
			act, comp     int
			spd, limitBPS int64
		)
		if s.mgr != nil {
			act, spd, comp = s.mgr.AggregateTelemetry()
			if lim := s.mgr.Limiter(); lim != nil {
				limitBPS = lim.LimitBPS()
			}
		}
		s.mu.Lock()
		hasGUI := s.hasGUI
		s.mu.Unlock()
		return PingResult{
			Version:       s.version,
			HasGUI:        hasGUI,
			ActiveTasks:   act,
			Completed:     comp,
			TotalSpeedBPS: spd,
			LimitBPS:      limitBPS,
		}, nil
	case MethodActivate:
		var req ActivatePayload
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &req); err != nil {
				return nil, err
			}
		}
		submitted := 0
		for _, rawURI := range req.URIs {
			u := strings.TrimSpace(rawURI)
			if u == "" {
				continue
			}
			if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "magnet:?") {
				if _, err := s.mgr.Submit(core.TaskSpec{URI: u}); err == nil {
					submitted++
				}
			}
		}
		s.mu.Lock()
		fn := s.onActivate
		hasGUI := s.hasGUI
		s.mu.Unlock()
		if fn != nil {
			go fn(req)
			return ActivateResult{Activated: true, HasGUI: hasGUI, SubmittedTasks: submitted}, nil
		}
		return ActivateResult{Activated: false, HasGUI: hasGUI, SubmittedTasks: submitted}, nil
	case MethodGetCaptureConfig:
		return s.CaptureConfig(), nil
	case MethodSetCaptureConfig:
		var cfg CaptureConfig
		if err := json.Unmarshal(payload, &cfg); err != nil {
			return nil, err
		}
		s.SetCaptureConfig(cfg)
		return s.CaptureConfig(), nil
	case MethodReportSniffed:
		var req struct {
			Resources []SniffedResource `json:"resources"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		added := s.RecordSniffedResources(req.Resources)
		return map[string]int{"added": added, "total": len(s.ListSniffedResources())}, nil
	case MethodListSniffed:
		return s.ListSniffedResources(), nil
	case MethodClearSniffed:
		return map[string]int{"cleared": s.ClearSniffedResources()}, nil
	case MethodSubmitTask:
		var spec core.TaskSpec
		if err := json.Unmarshal(payload, &spec); err != nil {
			return nil, err
		}
		return s.mgr.Submit(spec)
	case MethodListTasks:
		return s.mgr.List(), nil
	case MethodTaskControl:
		var ctrl TaskControlPayload
		if err := json.Unmarshal(payload, &ctrl); err != nil {
			return nil, err
		}
		var ok bool
		switch ctrl.Action {
		case "pause":
			ok = s.mgr.Pause(ctrl.ID)
		case "resume":
			ok = s.mgr.Resume(ctrl.ID)
		case "cancel":
			ok = s.mgr.Cancel(ctrl.ID)
		case "remove":
			ok = s.mgr.Remove(ctrl.ID, ctrl.DeleteFiles)
		default:
			return nil, fmt.Errorf("unknown control action %q", ctrl.Action)
		}
		return map[string]bool{"ok": ok}, nil
	case MethodClearCompleted:
		n := s.mgr.ClearCompleted()
		return map[string]int{"cleared": n}, nil
	case MethodInspectTorrent:
		if s.bt == nil {
			return nil, errors.New("bittorrent driver unavailable")
		}
		var req struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return s.bt.Inspect(ctx, req.URI)
	case MethodListAuth:
		if s.vault == nil {
			return []authvault.DomainCredentialRule{}, nil
		}
		return s.vault.ListRules(), nil
	case MethodAddAuth:
		if s.vault == nil {
			return nil, errors.New("auth vault unavailable")
		}
		var rule authvault.DomainCredentialRule
		if err := json.Unmarshal(payload, &rule); err != nil {
			return nil, err
		}
		return s.vault.AddRule(rule), nil
	case MethodRemoveAuth:
		if s.vault == nil {
			return nil, errors.New("auth vault unavailable")
		}
		var req struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": s.vault.RemoveRule(req.ID)}, nil
	case MethodHandoffSession:
		if s.vault == nil {
			return nil, errors.New("auth vault unavailable")
		}
		var sess authvault.EphemeralBrowserSession
		if err := json.Unmarshal(payload, &sess); err != nil {
			return nil, err
		}
		return s.vault.HandoffSession(sess), nil
	case MethodSetSpeedLimit:
		var req struct {
			BytesPerSec int64 `json:"bytes_per_sec"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		s.mgr.Limiter().SetLimitBPS(req.BytesPerSec)
		return map[string]int64{"limit_bps": s.mgr.Limiter().LimitBPS()}, nil
	default:
		return nil, fmt.Errorf("ipc: unknown method %q", method)
	}
}

// Client speaks authenticated JSON-RPC to the active local siphon instance.
type Client struct {
	endpoint string
}

// NewClient constructs an IPC client targeting endpoint (or DefaultEndpoint if empty).
func NewClient(endpoint string) *Client {
	if endpoint == "" {
		endpoint = DefaultEndpoint()
	}
	return &Client{endpoint: endpoint}
}

func (c *Client) dial() (net.Conn, error) {
	st, err := os.Stat(c.endpoint)
	if err != nil {
		return nil, err
	}
	if st.Mode()&os.ModeSocket != 0 {
		return net.DialTimeout("unix", c.endpoint, 2*time.Second)
	}
	// Regular pointer file (Windows loopback TCP or macOS/BSD overlong Unix socket pointer).
	raw, err := os.ReadFile(c.endpoint)
	if err != nil {
		return nil, err
	}
	target := strings.TrimSpace(string(raw))
	switch {
	case strings.HasPrefix(target, "unix://"):
		return net.DialTimeout("unix", strings.TrimPrefix(target, "unix://"), 2*time.Second)
	case strings.HasPrefix(target, "tcp://"):
		return net.DialTimeout("tcp", strings.TrimPrefix(target, "tcp://"), 2*time.Second)
	default:
		return net.DialTimeout("tcp", target, 2*time.Second)
	}
}

// Ping verifies whether an active siphon daemon or workbench instance is reachable.
func (c *Client) Ping() error {
	return c.Call(MethodPing, nil, nil)
}

// Call invokes method with payload and decodes the result into out (if non-nil).
func (c *Client) Call(method string, payload any, out any) error {
	tokBytes, err := os.ReadFile(tokenPathFor(c.endpoint))
	if err != nil {
		return err
	}
	conn, err := c.dial()
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))

	var rawPayload json.RawMessage
	if payload != nil {
		rawPayload, err = json.Marshal(payload)
		if err != nil {
			return err
		}
	}

	req := RequestEnvelope{
		ID:      "rpc_1",
		Token:   strings.TrimSpace(string(tokBytes)),
		Method:  method,
		Payload: rawPayload,
	}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return err
	}

	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	if !sc.Scan() {
		if err := sc.Err(); err != nil {
			return err
		}
		return errors.New("ipc: empty response from server")
	}
	var resp ResponseEnvelope
	if err := json.Unmarshal(sc.Bytes(), &resp); err != nil {
		return err
	}
	if !resp.OK {
		return errors.New(resp.Error)
	}
	if out != nil && len(resp.Result) > 0 {
		return json.Unmarshal(resp.Result, out)
	}
	return nil
}
