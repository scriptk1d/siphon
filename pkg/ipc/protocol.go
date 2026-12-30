// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package ipc

import (
	"bufio"
	"context"
	"crypto/rand"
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
	MethodInspectTorrent = "torrent.inspect"
	MethodListAuth       = "auth.list"
	MethodAddAuth        = "auth.add"
	MethodRemoveAuth     = "auth.remove"
	MethodHandoffSession = "auth.handoff_session"
	MethodSetSpeedLimit  = "config.set_speed_limit"
)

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

// TaskControlPayload requests pause, resume, or cancel on a task ID.
type TaskControlPayload struct {
	ID     string `json:"id"`
	Action string `json:"action"` // "pause" | "resume" | "cancel"
}

// PingResult reports active daemon health and aggregate throughput.
type PingResult struct {
	Version       string `json:"version"`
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

// Server hosts the local authenticated single-instance IPC control plane.
type Server struct {
	endpoint string
	token    string
	version  string
	mgr      *core.Manager
	vault    *authvault.Vault
	bt       *bittorrent.Driver
	ln       net.Listener
	mu       sync.Mutex
}

// NewServer binds the local IPC socket and writes the 0600 authentication token.
func NewServer(endpoint string, mgr *core.Manager, vault *authvault.Vault, bt *bittorrent.Driver) (*Server, error) {
	if endpoint == "" {
		endpoint = DefaultEndpoint()
	}
	if err := os.MkdirAll(filepath.Dir(endpoint), 0o700); err != nil {
		return nil, err
	}

	// Probe whether another live instance already owns the endpoint.
	if cl := NewClient(endpoint); cl.Ping() == nil {
		return nil, errors.New("ipc: another siphon instance is already listening")
	}

	var rawTok [24]byte
	_, _ = rand.Read(rawTok[:])
	tok := hex.EncodeToString(rawTok[:])

	var (
		ln  net.Listener
		err error
	)
	if runtime.GOOS == "windows" {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err == nil {
			_ = os.WriteFile(endpoint, []byte(ln.Addr().String()), 0o600)
		}
	} else {
		_ = os.Remove(endpoint)
		ln, err = net.Listen("unix", endpoint)
		if err == nil {
			_ = os.Chmod(endpoint, 0o600)
		}
	}
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(tokenPathFor(endpoint), []byte(tok), 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}

	return &Server{
		endpoint: endpoint,
		token:    tok,
		version:  "0.1.0",
		mgr:      mgr,
		vault:    vault,
		bt:       bt,
		ln:       ln,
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
		go s.handleConn(conn)
	}
}

// Close shuts down the listener and removes stale socket files.
func (s *Server) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return nil
	}
	err := s.ln.Close()
	if runtime.GOOS != "windows" {
		_ = os.Remove(s.endpoint)
	}
	return err
}

func (s *Server) handleConn(conn net.Conn) {
	defer conn.Close()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	enc := json.NewEncoder(conn)

	for sc.Scan() {
		var req RequestEnvelope
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			_ = enc.Encode(ResponseEnvelope{OK: false, Error: "malformed request JSON"})
			continue
		}
		if subtle.ConstantTimeCompare([]byte(req.Token), []byte(s.token)) != 1 {
			_ = enc.Encode(ResponseEnvelope{ID: req.ID, OK: false, Error: "unauthorized local IPC token"})
			continue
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
		act, spd, comp := s.mgr.AggregateTelemetry()
		return PingResult{
			Version:       s.version,
			ActiveTasks:   act,
			Completed:     comp,
			TotalSpeedBPS: spd,
			LimitBPS:      s.mgr.Limiter().LimitBPS(),
		}, nil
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
		default:
			return nil, fmt.Errorf("unknown control action %q", ctrl.Action)
		}
		return map[string]bool{"ok": ok}, nil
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
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return s.bt.Inspect(ctx, req.URI)
	case MethodListAuth:
		return map[string]any{
			"rules":    s.vault.ListRules(),
			"sessions": s.vault.ListSessions(),
		}, nil
	case MethodAddAuth:
		var rule authvault.DomainCredentialRule
		if err := json.Unmarshal(payload, &rule); err != nil {
			return nil, err
		}
		return s.vault.AddRule(rule), nil
	case MethodRemoveAuth:
		var req struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": s.vault.RemoveRule(req.ID)}, nil
	case MethodHandoffSession:
		var sess authvault.EphemeralBrowserSession
		if err := json.Unmarshal(payload, &sess); err != nil {
			return nil, err
		}
		return s.vault.HandoffSession(sess), nil
	case MethodSetSpeedLimit:
		var req struct {
			LimitBPS int64 `json:"limit_bps"`
		}
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, err
		}
		s.mgr.Limiter().SetLimitBPS(req.LimitBPS)
		return map[string]int64{"limit_bps": s.mgr.Limiter().LimitBPS()}, nil
	default:
		return nil, fmt.Errorf("ipc: unsupported method %q", method)
	}
}

// Client connects to an active local Siphon IPC server.
type Client struct {
	endpoint string
}

// NewClient creates a thin IPC client targeting endpoint (or DefaultEndpoint if empty).
func NewClient(endpoint string) *Client {
	if endpoint == "" {
		endpoint = DefaultEndpoint()
	}
	return &Client{endpoint: endpoint}
}

// Call sends one authenticated RPC request and unmarshals the response into dst.
func (c *Client) Call(method string, payload any, dst any) error {
	tokBytes, err := os.ReadFile(tokenPathFor(c.endpoint))
	if err != nil {
		return err
	}
	var conn net.Conn
	if runtime.GOOS == "windows" {
		addrBytes, aErr := os.ReadFile(c.endpoint)
		if aErr != nil {
			return aErr
		}
		conn, err = net.DialTimeout("tcp", strings.TrimSpace(string(addrBytes)), 2*time.Second)
	} else {
		conn, err = net.DialTimeout("unix", c.endpoint, 2*time.Second)
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))

	var rawPayload json.RawMessage
	if payload != nil {
		rawPayload, err = json.Marshal(payload)
		if err != nil {
			return err
		}
	}
	req := RequestEnvelope{
		ID:      "req_1",
		Token:   strings.TrimSpace(string(tokBytes)),
		Method:  method,
		Payload: rawPayload,
	}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return err
	}

	var resp ResponseEnvelope
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return err
	}
	if !resp.OK {
		return errors.New(resp.Error)
	}
	if dst != nil && len(resp.Result) > 0 {
		return json.Unmarshal(resp.Result, dst)
	}
	return nil
}

// Ping checks whether a live local instance is reachable.
func (c *Client) Ping() error {
	var res PingResult
	return c.Call(MethodPing, nil, &res)
}
