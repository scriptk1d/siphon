// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package ftp

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/core"
)

type mockFTPServer struct {
	ln       net.Listener
	files    map[string][]byte
	require  map[string]string // user -> pass (if non-empty, anonymous rejected)
	disableE bool              // force PASV fallback
	mu       sync.Mutex
	closed   bool
}

func startMockFTP(t *testing.T, files map[string][]byte, require map[string]string, disableEPSV bool) *mockFTPServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock ftp: %v", err)
	}
	s := &mockFTPServer{
		ln:       ln,
		files:    files,
		require:  require,
		disableE: disableEPSV,
	}
	go s.serve()
	t.Cleanup(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		_ = ln.Close()
	})
	return s
}

func (s *mockFTPServer) addr() string { return s.ln.Addr().String() }

func (s *mockFTPServer) serve() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handle(c)
	}
}

func (s *mockFTPServer) handle(ctrl net.Conn) {
	defer ctrl.Close()
	r := bufio.NewReader(ctrl)
	write := func(line string) {
		_, _ = fmt.Fprintf(ctrl, "%s\r\n", line)
	}
	// Multi-line RFC 959 greeting exercises multi-line reply parser.
	write("220-Mock Siphon FTP Server")
	write("220 Ready")

	var (
		user     string
		authed   bool
		dataLn   net.Listener
		restFrom int64
	)
	defer func() {
		if dataLn != nil {
			_ = dataLn.Close()
		}
	}()

	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		parts := strings.SplitN(line, " ", 2)
		cmd := strings.ToUpper(parts[0])
		arg := ""
		if len(parts) > 1 {
			arg = parts[1]
		}
		switch cmd {
		case "USER":
			user = arg
			write("331 Password required")
		case "PASS":
			if len(s.require) > 0 {
				if want, ok := s.require[user]; !ok || want != arg {
					write("530 Login incorrect")
					continue
				}
			}
			authed = true
			write("230 Logged in")
		case "TYPE":
			write("200 Type set")
		case "SIZE":
			if !authed {
				write("530 Not logged in")
				continue
			}
			data, ok := s.files[arg]
			if !ok {
				write("550 File not found")
				continue
			}
			write(fmt.Sprintf("213 %d", len(data)))
		case "EPSV":
			if s.disableE {
				write("502 Command not implemented")
				continue
			}
			if dataLn != nil {
				_ = dataLn.Close()
			}
			ln, lErr := net.Listen("tcp", "127.0.0.1:0")
			if lErr != nil {
				write("425 Can't open data connection")
				continue
			}
			dataLn = ln
			port := ln.Addr().(*net.TCPAddr).Port
			write(fmt.Sprintf("229 Entering Extended Passive Mode (|||%d|)", port))
		case "PASV":
			if dataLn != nil {
				_ = dataLn.Close()
			}
			ln, lErr := net.Listen("tcp", "127.0.0.1:0")
			if lErr != nil {
				write("425 Can't open data connection")
				continue
			}
			dataLn = ln
			port := ln.Addr().(*net.TCPAddr).Port
			write(fmt.Sprintf("227 Entering Passive Mode (127,0,0,1,%d,%d)", port/256, port%256))
		case "REST":
			n, pErr := strconv.ParseInt(arg, 10, 64)
			if pErr != nil || n < 0 {
				write("501 Invalid REST offset")
				continue
			}
			restFrom = n
			write(fmt.Sprintf("350 Restarting at %d", n))
		case "RETR":
			if !authed {
				write("530 Not logged in")
				continue
			}
			data, ok := s.files[arg]
			if !ok {
				write("550 File not found")
				continue
			}
			if dataLn == nil {
				write("425 Use PASV or EPSV first")
				continue
			}
			write("150 Opening BINARY mode data connection")
			dc, dErr := dataLn.Accept()
			if dErr != nil {
				write("425 Accept failed")
				continue
			}
			offset := restFrom
			restFrom = 0
			if offset > int64(len(data)) {
				offset = int64(len(data))
			}
			_, _ = dc.Write(data[offset:])
			_ = dc.Close()
			_ = dataLn.Close()
			dataLn = nil
			write("226 Transfer complete")
		case "QUIT":
			write("221 Goodbye")
			return
		default:
			write("502 Unsupported command")
		}
	}
}

func TestFTPAnonymousEPSVAndPASVFallback(t *testing.T) {
	payload := bytes.Repeat([]byte("siphon-ftp-data-"), 4096)

	for _, tc := range []struct {
		name        string
		disableEPSV bool
	}{
		{"EPSV", false},
		{"PASVFallback", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := startMockFTP(t, map[string][]byte{"/pub/archive.bin": payload}, nil, tc.disableEPSV)
			dlDir := t.TempDir()
			drv := NewDriver(nil)
			uri := "ftp://" + srv.addr() + "/pub/archive.bin"
			if !drv.Supports(uri) {
				t.Fatalf("expected driver to support %s", uri)
			}
			err := drv.Execute(context.Background(), core.TaskSpec{
				ID:      "ftp-1",
				URI:     uri,
				SaveDir: dlDir,
			}, nil)
			if err != nil {
				t.Fatalf("Execute failed: %v", err)
			}
			got, err := os.ReadFile(filepath.Join(dlDir, "archive.bin"))
			if err != nil {
				t.Fatalf("read downloaded file: %v", err)
			}
			if !bytes.Equal(got, payload) {
				t.Fatalf("payload mismatch: got %d bytes, want %d", len(got), len(payload))
			}
		})
	}
}

func TestFTPAuthVaultResumeAndErrors(t *testing.T) {
	payload := []byte("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
	srv := startMockFTP(t, map[string][]byte{"/secret/data.txt": payload}, map[string]string{"alice": "s3cr3t"}, false)

	vault, err := authvault.NewVault(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	vault.AddRule(authvault.DomainCredentialRule{
		Label:    "LocalFTP",
		HostGlob: "127.0.0.1",
		Scheme:   authvault.SchemeBasic,
		Username: "alice",
		Secret:   "s3cr3t",
	})

	// 1. Pre-seed partial file to exercise REST resume.
	dlDir := t.TempDir()
	partPath := filepath.Join(dlDir, "data.txt.siphon.part")
	if err := os.WriteFile(partPath, payload[:20], 0o644); err != nil {
		t.Fatal(err)
	}

	drv := NewDriver(vault)
	err = drv.Execute(context.Background(), core.TaskSpec{
		ID:      "ftp-auth-resume",
		URI:     "ftp://" + srv.addr() + "/secret/data.txt",
		SaveDir: dlDir,
	}, nil)
	if err != nil {
		t.Fatalf("authenticated resume Execute failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dlDir, "data.txt"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("resumed content mismatch: got %q err=%v", string(got), err)
	}

	// 2. Wrong password rejected with auth error.
	badDrv := NewDriver(nil)
	if err := badDrv.Execute(context.Background(), core.TaskSpec{
		ID:      "ftp-bad-auth",
		URI:     "ftp://alice:wrong@" + srv.addr() + "/secret/data.txt",
		SaveDir: t.TempDir(),
	}, nil); err == nil {
		t.Fatal("expected auth failure for wrong password")
	}

	// 3. CRLF injection rejected before dialing.
	if err := drv.Execute(context.Background(), core.TaskSpec{
		ID:      "ftp-crlf",
		URI:     "ftp://127.0.0.1:21/file%0d%0aQUIT",
		SaveDir: t.TempDir(),
	}, nil); err == nil {
		t.Fatal("expected CRLF injection rejected")
	}

	// 4. Manager auto-routing integration.
	mgr, err := core.NewManager(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		mgr.Shutdown(ctx)
	})
	mgr.RegisterDriver(NewDriver(vault))
	snap, err := mgr.Submit(core.TaskSpec{URI: "ftp://" + srv.addr() + "/secret/data.txt"})
	if err != nil {
		t.Fatalf("Manager Submit ftp: %v", err)
	}
	if snap.Spec.Protocol != core.ProtocolFTP {
		t.Fatalf("expected auto-routed ProtocolFTP, got %q", snap.Spec.Protocol)
	}
}

func TestFTPParsers(t *testing.T) {
	if p, err := parseEPSVPort("Entering Extended Passive Mode (|||41234|)"); err != nil || p != 41234 {
		t.Fatalf("parseEPSVPort = (%d, %v)", p, err)
	}
	if _, err := parseEPSVPort("bad reply"); err == nil {
		t.Fatal("expected malformed EPSV error")
	}
	if addr, err := parsePASVAddr("227 Entering Passive Mode (127,0,0,1,195,80)"); err != nil || addr != "127.0.0.1:50000" {
		t.Fatalf("parsePASVAddr = (%q, %v)", addr, err)
	}
	if _, err := parsePASVAddr("227 bad (1,2,3)"); err == nil {
		t.Fatal("expected malformed PASV error")
	}
}
