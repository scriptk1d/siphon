// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package tftp

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/scriptk1d/siphon/pkg/core"
)

func startMockTFTP(t *testing.T, files map[string][]byte, useOACK bool) string {
	t.Helper()
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("listen mock tftp: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	go func() {
		buf := make([]byte, 2048)
		for {
			n, clientAddr, rErr := conn.ReadFromUDP(buf)
			if rErr != nil {
				return
			}
			if n < 4 || binary.BigEndian.Uint16(buf[:2]) != opRRQ {
				continue
			}
			parts := bytes.Split(buf[2:n], []byte{0})
			if len(parts) < 2 {
				continue
			}
			name := string(parts[0])
			data, ok := files[name]
			go serveTFTPTransfer(clientAddr, name, data, ok, useOACK)
		}
	}()
	return conn.LocalAddr().String()
}

func serveTFTPTransfer(client *net.UDPAddr, _ string, data []byte, found bool, useOACK bool) {
	sc, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		return
	}
	defer sc.Close()

	if !found {
		var pkt bytes.Buffer
		_ = binary.Write(&pkt, binary.BigEndian, opERROR)
		_ = binary.Write(&pkt, binary.BigEndian, uint16(1))
		pkt.WriteString("File not found")
		pkt.WriteByte(0)
		_, _ = sc.WriteToUDP(pkt.Bytes(), client)
		return
	}

	blkSize := defaultBlockSize
	ackBuf := make([]byte, 64)
	if useOACK {
		blkSize = preferredBlkSize
		var oack bytes.Buffer
		_ = binary.Write(&oack, binary.BigEndian, opOACK)
		oack.WriteString("blksize")
		oack.WriteByte(0)
		oack.WriteString(strconv.Itoa(blkSize))
		oack.WriteByte(0)
		oack.WriteString("tsize")
		oack.WriteByte(0)
		oack.WriteString(strconv.Itoa(len(data)))
		oack.WriteByte(0)
		_, _ = sc.WriteToUDP(oack.Bytes(), client)
		_ = sc.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, _, rErr := sc.ReadFromUDP(ackBuf); rErr != nil {
			return
		}
	}

	var block uint16 = 1
	for off := 0; ; off += blkSize {
		end := off + blkSize
		if end > len(data) {
			end = len(data)
		}
		var pkt bytes.Buffer
		_ = binary.Write(&pkt, binary.BigEndian, opDATA)
		_ = binary.Write(&pkt, binary.BigEndian, block)
		pkt.Write(data[off:end])
		_, _ = sc.WriteToUDP(pkt.Bytes(), client)

		_ = sc.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, rErr := sc.ReadFromUDP(ackBuf)
		if rErr != nil {
			return
		}
		if end-off < blkSize {
			return
		}
		block++
	}
}

func TestTFTPOACKAndClassicFallback(t *testing.T) {
	payload := bytes.Repeat([]byte("firmware-block-"), 300) // > 4KB (multiple blocks)

	for _, tc := range []struct {
		name    string
		useOACK bool
	}{
		{"OACK_blksize_tsize", true},
		{"Classic_512B", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr := startMockTFTP(t, map[string][]byte{"fw.bin": payload}, tc.useOACK)
			dlDir := t.TempDir()
			drv := NewDriver()
			uri := "tftp://" + addr + "/fw.bin"
			if !drv.Supports(uri) {
				t.Fatalf("expected driver to support %s", uri)
			}
			if err := drv.Execute(context.Background(), core.TaskSpec{
				ID:      "tftp-1",
				URI:     uri,
				SaveDir: dlDir,
			}, nil); err != nil {
				t.Fatalf("Execute failed: %v", err)
			}
			got, err := os.ReadFile(filepath.Join(dlDir, "fw.bin"))
			if err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("TFTP payload mismatch: got %d bytes, want %d (err=%v)", len(got), len(payload), err)
			}
		})
	}
}

func TestTFTPErrorAndManagerRouting(t *testing.T) {
	addr := startMockTFTP(t, nil, false)
	drv := NewDriver()
	if err := drv.Execute(context.Background(), core.TaskSpec{
		ID:      "tftp-404",
		URI:     "tftp://" + addr + "/missing.bin",
		SaveDir: t.TempDir(),
	}, nil); err == nil {
		t.Fatal("expected server ERROR packet to return error")
	}

	mgr, err := core.NewManager(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		mgr.Shutdown(ctx)
	})
	mgr.RegisterDriver(NewDriver())
	snap, err := mgr.Submit(core.TaskSpec{URI: "tftp://" + addr + "/missing.bin"})
	if err != nil {
		t.Fatalf("Manager Submit tftp: %v", err)
	}
	if snap.Spec.Protocol != core.ProtocolTFTP {
		t.Fatalf("expected auto-routed ProtocolTFTP, got %q", snap.Spec.Protocol)
	}
}
