// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package scp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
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

func startMockSCPServer(t *testing.T, fileName string, payload []byte, user, pass string) (string, ssh.PublicKey) {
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
					go func() {
						defer ch.Close()
						for req := range sReqs {
							if req.Type == "exec" {
								_ = req.Reply(true, nil)
								var ack [1]byte
								_, _ = io.ReadFull(ch, ack[:])
								_, _ = fmt.Fprintf(ch, "C0644 %d %s\n", len(payload), fileName)
								_, _ = io.ReadFull(ch, ack[:])
								_, _ = ch.Write(payload)
								_, _ = ch.Write([]byte{0})
								_, _ = io.ReadFull(ch, ack[:])
								_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
								return
							}
							_ = req.Reply(false, nil)
						}
					}()
				}
			}(c)
		}
	}()
	return ln.Addr().String(), signer.PublicKey()
}

func TestSCPDownloadAuthAndRouting(t *testing.T) {
	payload := bytes.Repeat([]byte("siphon-scp-data-"), 2048)
	addr, hostKey := startMockSCPServer(t, "archive.tar.gz", payload, "ops", "topsecret")

	vault, err := authvault.NewVault(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	vault.AddRule(authvault.DomainCredentialRule{
		Label:    "LocalSCP",
		HostGlob: "127.0.0.1",
		Scheme:   authvault.SchemeBasic,
		Username: "ops",
		Secret:   "topsecret",
	})

	drv := NewDriver(vault)
	drv.HostKeyCallback = ssh.FixedHostKey(hostKey)
	uri := "scp://" + addr + "/var/backups/archive.tar.gz"
	if !drv.Supports(uri) {
		t.Fatal("expected scp:// supported")
	}

	dlDir := t.TempDir()
	if err := drv.Execute(context.Background(), core.TaskSpec{
		ID:      "scp-1",
		URI:     uri,
		SaveDir: dlDir,
	}, nil); err != nil {
		t.Fatalf("SCP Execute failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dlDir, "archive.tar.gz"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("SCP payload mismatch: got %d want %d (err=%v)", len(got), len(payload), err)
	}

	// Manager auto-routing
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
	if err != nil || snap.Spec.Protocol != core.ProtocolSCP {
		t.Fatalf("expected auto-routed ProtocolSCP, got %+v err=%v", snap.Spec.Protocol, err)
	}
}
