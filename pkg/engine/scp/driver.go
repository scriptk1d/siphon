// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package scp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/core"
)

const (
	defaultSCPPort  = "22"
	dialTimeout     = 20 * time.Second
	progressBuckets = 64
)

// Driver implements Pure-Go SCP downloads (scp://user:pass@host:port/path) over golang.org/x/crypto/ssh.
type Driver struct {
	Vault           *authvault.Vault
	HostKeyCallback ssh.HostKeyCallback
}

// NewDriver constructs an SCP transport driver wired to the optional AuthVault.
func NewDriver(vault *authvault.Vault) *Driver {
	return &Driver{Vault: vault}
}

// Kind identifies this driver inside the transfer kernel.
func (d *Driver) Kind() core.ProtocolKind { return core.ProtocolSCP }

// Supports matches scp:// URIs.
func (d *Driver) Supports(uri string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(uri)), "scp://")
}

// Execute downloads a remote file using the SCP sink protocol (scp -f -- <path>).
func (d *Driver) Execute(ctx context.Context, spec core.TaskSpec, rep core.ProgressReporter) error {
	u, err := url.Parse(strings.TrimSpace(spec.URI))
	if err != nil {
		return fmt.Errorf("scp: invalid URI: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "scp") {
		return fmt.Errorf("scp: unsupported scheme %q", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("scp: missing host")
	}
	port := u.Port()
	if port == "" {
		port = defaultSCPPort
	}
	remotePath := u.EscapedPath()
	if remotePath == "" || remotePath == "/" {
		return errors.New("scp: missing remote file path")
	}
	if unescaped, uErr := url.PathUnescape(remotePath); uErr == nil {
		remotePath = unescaped
	}
	if strings.ContainsAny(remotePath, "\r\n\x00") {
		return errors.New("scp: invalid control characters in path")
	}

	user, pass := d.resolveCredentials(u, host, remotePath, spec.AuthProfileID)
	if user == "" {
		return errors.New("scp: missing username")
	}
	hkCallback, err := d.hostKeyCallback()
	if err != nil {
		return err
	}

	if rep != nil {
		rep.SetState(core.StateProbing, fmt.Sprintf("Connecting to %s", host))
	}

	addr := net.JoinHostPort(host, port)
	dialer := &net.Dialer{Timeout: dialTimeout}
	tcpConn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("scp: dial %s: %w", addr, err)
	}
	defer tcpConn.Close()

	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-ctx.Done():
			_ = tcpConn.Close()
		case <-stopWatch:
		}
	}()

	cfg := &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{ssh.Password(pass)},
		HostKeyCallback: hkCallback,
		Timeout:         dialTimeout,
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(tcpConn, addr, cfg)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unable to authenticate") && rep != nil {
			rep.MarkAuthExpired(err.Error())
		}
		return fmt.Errorf("scp: ssh handshake: %w", err)
	}
	client := ssh.NewClient(sshConn, chans, reqs)
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return fmt.Errorf("scp: new session: %w", err)
	}
	defer session.Close()

	wPipe, err := session.StdinPipe()
	if err != nil {
		return err
	}
	rPipe, err := session.StdoutPipe()
	if err != nil {
		return err
	}
	if err := session.Start("scp -f -- " + shellQuote(remotePath)); err != nil {
		return fmt.Errorf("scp: start: %w", err)
	}

	br := bufio.NewReader(rPipe)
	// Initial ready byte.
	if _, err := wPipe.Write([]byte{0}); err != nil {
		return err
	}

	hdr, err := br.ReadString('\n')
	if err != nil {
		return fmt.Errorf("scp: read header: %w", err)
	}
	if len(hdr) == 0 || hdr[0] != 'C' {
		return fmt.Errorf("scp: unexpected header %q", strings.TrimSpace(hdr))
	}
	totalBytes, remoteName, err := parseCHeader(hdr)
	if err != nil {
		return err
	}

	fileName := spec.FileName
	if fileName == "" {
		fileName = core.SanitizeFileName(remoteName, "download.bin")
	}
	if err := os.MkdirAll(spec.SaveDir, 0o755); err != nil {
		return err
	}
	destPath := filepath.Join(spec.SaveDir, fileName)
	partPath := destPath + ".siphon.part"

	out, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if out != nil {
			_ = out.Close()
		}
	}()

	// Acknowledge header to begin stream.
	if _, err := wPipe.Write([]byte{0}); err != nil {
		return err
	}

	if rep != nil {
		rep.SetResolvedTarget(fileName, destPath, totalBytes, false)
		rep.SetState(core.StateActive, "Downloading via SCP")
	}

	buf := make([]byte, 64*1024)
	var done int64
	start := time.Now()
	lastTick := start
	for done < totalBytes {
		if err := ctx.Err(); err != nil {
			return err
		}
		want := int64(len(buf))
		if rem := totalBytes - done; rem < want {
			want = rem
		}
		n, rErr := br.Read(buf[:want])
		if n > 0 {
			if rep != nil && rep.Limiter() != nil {
				if lErr := rep.Limiter().WaitN(ctx, n); lErr != nil {
					return lErr
				}
			}
			if _, wErr := out.Write(buf[:n]); wErr != nil {
				return wErr
			}
			done += int64(n)
			now := time.Now()
			if rep != nil && now.Sub(lastTick) >= 100*time.Millisecond {
				elapsed := now.Sub(start).Seconds()
				var speed int64
				if elapsed > 0 {
					speed = int64(float64(done) / elapsed)
				}
				rep.UpdateProgress(done, speed, 1, 0, progressBucketsFor(done, totalBytes), "SCP transfer")
				lastTick = now
			}
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) && done >= totalBytes {
				break
			}
			return rErr
		}
	}

	// Read trailing status byte and send final ack.
	var status [1]byte
	if _, err := io.ReadFull(br, status[:]); err == nil && status[0] != 0 {
		return fmt.Errorf("scp: remote error byte %d", status[0])
	}
	_, _ = wPipe.Write([]byte{0})
	_ = wPipe.Close()
	_ = session.Wait()

	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	out = nil

	finalDest := destPath
	if _, sErr := os.Stat(finalDest); sErr == nil {
		finalDest = core.UniqueDestPath(destPath, nil)
	}
	if err := os.Rename(partPath, finalDest); err != nil {
		return err
	}
	if rep != nil {
		rep.SetResolvedTarget(filepath.Base(finalDest), finalDest, totalBytes, false)
		rep.UpdateProgress(done, 0, 0, 0, fullBuckets(), "Completed")
	}
	return nil
}

func (d *Driver) resolveCredentials(u *url.URL, host, remotePath, profileID string) (string, string) {
	if u.User != nil {
		user := u.User.Username()
		pass, _ := u.User.Password()
		if user != "" {
			return user, pass
		}
	}
	if d.Vault != nil {
		if user, pass, ok := d.Vault.LookupBasicForHost(host, remotePath, profileID); ok && user != "" {
			return user, pass
		}
	}
	return "", ""
}

func (d *Driver) hostKeyCallback() (ssh.HostKeyCallback, error) {
	if d.HostKeyCallback != nil {
		return d.HostKeyCallback, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("scp: locate known_hosts: %w", err)
	}
	khPath := filepath.Join(home, ".ssh", "known_hosts")
	cb, err := knownhosts.New(khPath)
	if err != nil {
		return nil, fmt.Errorf("scp: load %s: %w", khPath, err)
	}
	return cb, nil
}

func parseCHeader(hdr string) (int64, string, error) {
	parts := strings.SplitN(strings.TrimRight(hdr, "\r\n"), " ", 3)
	if len(parts) != 3 {
		return 0, "", fmt.Errorf("scp: malformed C header %q", strings.TrimSpace(hdr))
	}
	size, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || size < 0 {
		return 0, "", fmt.Errorf("scp: invalid file size %q", parts[1])
	}
	return size, parts[2], nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func progressBucketsFor(done, total int64) []core.BucketState {
	b := make([]core.BucketState, progressBuckets)
	if total <= 0 {
		return b
	}
	filled := int(float64(done) / float64(total) * progressBuckets)
	if filled > progressBuckets {
		filled = progressBuckets
	}
	for i := 0; i < filled; i++ {
		b[i] = core.BucketCompleted
	}
	if filled < progressBuckets {
		b[filled] = core.BucketActive
	}
	return b
}

func fullBuckets() []core.BucketState {
	b := make([]core.BucketState, progressBuckets)
	for i := range b {
		b[i] = core.BucketCompleted
	}
	return b
}
