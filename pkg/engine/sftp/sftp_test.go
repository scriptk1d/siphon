// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package sftp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/core"
)

func startMockSFTPServer(t *testing.T, files map[string][]byte, user, pass string) (addr string, hostPub ssh.PublicKey) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(conn ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
			if conn.User() == user && string(p) == pass {
				return nil, nil
			}
			return nil, io.EOF
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, chans, reqs, hErr := ssh.NewServerConn(conn, cfg)
				if hErr != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					if nc.ChannelType() != "session" {
						_ = nc.Reject(ssh.UnknownChannelType, "unsupported")
						continue
					}
					ch, sReqs, cErr := nc.Accept()
					if cErr != nil {
						continue
					}
					go handleMockSFTPSession(ch, sReqs, files)
				}
			}(c)
		}
	}()
	return ln.Addr().String(), signer.PublicKey()
}

func handleMockSFTPSession(ch ssh.Channel, reqs <-chan *ssh.Request, files map[string][]byte) {
	defer ch.Close()
	for req := range reqs {
		if req.Type == "subsystem" && len(req.Payload) >= 4 && string(req.Payload[4:]) == "sftp" {
			_ = req.Reply(true, nil)
			break
		}
		_ = req.Reply(false, nil)
	}

	writePkt := func(typ byte, payload []byte) error {
		var hdr [5]byte
		binary.BigEndian.PutUint32(hdr[0:4], uint32(1+len(payload)))
		hdr[4] = typ
		if _, err := ch.Write(hdr[:]); err != nil {
			return err
		}
		_, err := ch.Write(payload)
		return err
	}
	readStr := func(b []byte, off int) (string, int) {
		l := int(binary.BigEndian.Uint32(b[off : off+4]))
		return string(b[off+4 : off+4+l]), off + 4 + l
	}

	openFiles := map[string][]byte{}
	var lenBuf [4]byte
	for {
		if _, err := io.ReadFull(ch, lenBuf[:]); err != nil {
			return
		}
		pktLen := binary.BigEndian.Uint32(lenBuf[:])
		pkt := make([]byte, pktLen)
		if _, err := io.ReadFull(ch, pkt); err != nil {
			return
		}
		typ := pkt[0]
		p := pkt[1:]
		switch typ {
		case fxpInit:
			var out [4]byte
			binary.BigEndian.PutUint32(out[:], 3)
			_ = writePkt(fxpVersion, out[:])
		case fxpStat:
			id := binary.BigEndian.Uint32(p[0:4])
			path, _ := readStr(p, 4)
			data, ok := files[path]
			var b bytes.Buffer
			_ = binary.Write(&b, binary.BigEndian, id)
			if !ok {
				_ = binary.Write(&b, binary.BigEndian, uint32(2))
				writeSSHString(&b, "not found")
				_ = writePkt(fxpStatus, b.Bytes())
				continue
			}
			_ = binary.Write(&b, binary.BigEndian, attrSize)
			_ = binary.Write(&b, binary.BigEndian, uint64(len(data)))
			_ = writePkt(fxpAttrs, b.Bytes())
		case fxpOpen:
			id := binary.BigEndian.Uint32(p[0:4])
			path, _ := readStr(p, 4)
			data, ok := files[path]
			var b bytes.Buffer
			_ = binary.Write(&b, binary.BigEndian, id)
			if !ok {
				_ = binary.Write(&b, binary.BigEndian, uint32(2))
				writeSSHString(&b, "not found")
				_ = writePkt(fxpStatus, b.Bytes())
				continue
			}
			openFiles["h1"] = data
			writeSSHString(&b, "h1")
			_ = writePkt(fxpHandle, b.Bytes())
		case fxpRead:
			id := binary.BigEndian.Uint32(p[0:4])
			h, off := readStr(p, 4)
			offset := binary.BigEndian.Uint64(p[off : off+8])
			length := binary.BigEndian.Uint32(p[off+8 : off+12])
			data := openFiles[h]
			var b bytes.Buffer
			_ = binary.Write(&b, binary.BigEndian, id)
			if offset >= uint64(len(data)) {
				_ = binary.Write(&b, binary.BigEndian, fxEOF)
				writeSSHString(&b, "EOF")
				_ = writePkt(fxpStatus, b.Bytes())
				continue
			}
			end := offset + uint64(length)
			if end > uint64(len(data)) {
				end = uint64(len(data))
			}
			chunk := data[offset:end]
			_ = binary.Write(&b, binary.BigEndian, uint32(len(chunk)))
			b.Write(chunk)
			_ = writePkt(fxpData, b.Bytes())
		case fxpClose:
			id := binary.BigEndian.Uint32(p[0:4])
			var b bytes.Buffer
			_ = binary.Write(&b, binary.BigEndian, id)
			_ = binary.Write(&b, binary.BigEndian, fxOK)
			writeSSHString(&b, "OK")
			_ = writePkt(fxpStatus, b.Bytes())
		}
	}
}

func TestSFTPDownloadResumeAuthAndRouting(t *testing.T) {
	payload := bytes.Repeat([]byte("siphon-sftp-stream-"), 5000)
	addr, hostKey := startMockSFTPServer(t, map[string][]byte{"/srv/release.tar.zst": payload}, "dev", "pass123")

	vault, err := authvault.NewVault(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	vault.AddRule(authvault.DomainCredentialRule{
		Label:    "LocalSSH",
		HostGlob: "127.0.0.1",
		Scheme:   authvault.SchemeBasic,
		Username: "dev",
		Secret:   "pass123",
	})

	dlDir := t.TempDir()
	// Pre-seed partial file to verify offset resume.
	if err := os.WriteFile(filepath.Join(dlDir, "release.tar.zst.siphon.part"), payload[:4096], 0o644); err != nil {
		t.Fatal(err)
	}

	drv := NewDriver(vault)
	drv.HostKeyCallback = ssh.FixedHostKey(hostKey)
	uri := "sftp://" + addr + "/srv/release.tar.zst"
	if !drv.Supports(uri) {
		t.Fatalf("expected driver to support %s", uri)
	}
	if err := drv.Execute(context.Background(), core.TaskSpec{
		ID:      "sftp-1",
		URI:     uri,
		SaveDir: dlDir,
	}, nil); err != nil {
		t.Fatalf("SFTP Execute failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dlDir, "release.tar.zst"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("SFTP payload mismatch: got %d bytes, want %d (err=%v)", len(got), len(payload), err)
	}

	// Auth failure rejected.
	bad := NewDriver(nil)
	bad.HostKeyCallback = ssh.FixedHostKey(hostKey)
	if err := bad.Execute(context.Background(), core.TaskSpec{
		ID:      "sftp-bad",
		URI:     "sftp://dev:wrong@" + addr + "/srv/release.tar.zst",
		SaveDir: t.TempDir(),
	}, nil); err == nil {
		t.Fatal("expected auth error for wrong password")
	}

	// Core Manager auto-routing.
	mgr, err := core.NewManager(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		mgr.Shutdown(ctx)
	})
	mgr.RegisterDriver(drv)
	snap, err := mgr.Submit(core.TaskSpec{URI: uri})
	if err != nil {
		t.Fatalf("Manager Submit sftp: %v", err)
	}
	if snap.Spec.Protocol != core.ProtocolSFTP {
		t.Fatalf("expected auto-routed ProtocolSFTP, got %q", snap.Spec.Protocol)
	}
}
