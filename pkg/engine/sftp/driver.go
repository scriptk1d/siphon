// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package sftp

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/core"
)

const (
	defaultSFTPPort = "22"
	dialTimeout     = 20 * time.Second
	chunkSize       = 64 * 1024
	maxPacketBytes  = 4 * 1024 * 1024
	progressBuckets = 64

	fxpInit    byte = 1
	fxpVersion byte = 2
	fxpOpen    byte = 3
	fxpClose   byte = 4
	fxpRead    byte = 5
	fxpStat    byte = 17
	fxpStatus  byte = 101
	fxpHandle  byte = 102
	fxpData    byte = 103
	fxpAttrs   byte = 105

	fxfRead uint32 = 0x00000001

	fxOK  uint32 = 0
	fxEOF uint32 = 1

	attrSize uint32 = 0x00000001
)

// Driver implements Pure-Go SFTP v3 downloads directly over golang.org/x/crypto/ssh.
type Driver struct {
	Vault           *authvault.Vault
	HostKeyCallback ssh.HostKeyCallback
}

// NewDriver constructs an SFTP transport driver wired to the optional AuthVault.
func NewDriver(vault *authvault.Vault) *Driver {
	return &Driver{Vault: vault}
}

// Kind identifies this driver inside the transfer kernel.
func (d *Driver) Kind() core.ProtocolKind { return core.ProtocolSFTP }

// Supports matches sftp:// URIs.
func (d *Driver) Supports(uri string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(uri)), "sftp://")
}

// Execute downloads a remote file over SFTP v3 with offset resume, rate limiting,
// host-key verification via ~/.ssh/known_hosts (or custom HostKeyCallback), and progress updates.
func (d *Driver) Execute(ctx context.Context, spec core.TaskSpec, rep core.ProgressReporter) error {
	u, err := url.Parse(strings.TrimSpace(spec.URI))
	if err != nil {
		return fmt.Errorf("sftp: invalid URI: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "sftp") {
		return fmt.Errorf("sftp: unsupported scheme %q", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("sftp: missing host")
	}
	port := u.Port()
	if port == "" {
		port = defaultSFTPPort
	}
	remotePath := u.EscapedPath()
	if remotePath == "" || remotePath == "/" {
		return errors.New("sftp: missing remote file path")
	}
	if unescaped, uErr := url.PathUnescape(remotePath); uErr == nil {
		remotePath = unescaped
	}

	user, pass := d.resolveCredentials(u, host, remotePath, spec.AuthProfileID)
	if user == "" {
		return errors.New("sftp: missing username")
	}

	hkCallback, err := d.hostKeyCallback()
	if err != nil {
		return err
	}

	fileName := spec.FileName
	if fileName == "" {
		fileName = core.SanitizeFileName(filepath.Base(remotePath), "download.bin")
	}
	if err := os.MkdirAll(spec.SaveDir, 0o755); err != nil {
		return err
	}
	destPath := filepath.Join(spec.SaveDir, fileName)
	partPath := destPath + ".siphon.part"

	var resumeOffset uint64
	if st, sErr := os.Stat(partPath); sErr == nil && !st.IsDir() && st.Size() > 0 {
		resumeOffset = uint64(st.Size())
	}

	if rep != nil {
		rep.SetState(core.StateProbing, fmt.Sprintf("Connecting to %s", host))
	}

	addr := net.JoinHostPort(host, port)
	dialer := &net.Dialer{Timeout: dialTimeout}
	tcpConn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("sftp: dial %s: %w", addr, err)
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
		if isAuthError(err) && rep != nil {
			rep.MarkAuthExpired(err.Error())
		}
		return fmt.Errorf("sftp: ssh handshake: %w", err)
	}
	client := ssh.NewClient(sshConn, chans, reqs)
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		return fmt.Errorf("sftp: new session: %w", err)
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
	if err := session.RequestSubsystem("sftp"); err != nil {
		return fmt.Errorf("sftp: subsystem request: %w", err)
	}

	sc := &sftpConn{r: rPipe, w: wPipe}
	if err := sc.init(); err != nil {
		return err
	}

	totalBytes, hasSize := sc.statSize(remotePath)
	if hasSize && resumeOffset >= totalBytes && totalBytes > 0 {
		if resumeOffset == totalBytes {
			if err := os.Rename(partPath, destPath); err != nil {
				return err
			}
			if rep != nil {
				rep.SetResolvedTarget(fileName, destPath, int64(totalBytes), true)
				rep.UpdateProgress(int64(totalBytes), 0, 0, 0, fullBuckets(), "Completed")
			}
			return nil
		}
		resumeOffset = 0
		_ = os.Remove(partPath)
	}

	handle, err := sc.openRead(remotePath)
	if err != nil {
		return err
	}
	defer sc.closeHandle(handle)

	flags := os.O_CREATE | os.O_WRONLY
	if resumeOffset > 0 {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	out, err := os.OpenFile(partPath, flags, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if out != nil {
			_ = out.Close()
		}
	}()

	if rep != nil {
		rep.SetResolvedTarget(fileName, destPath, int64(totalBytes), true)
		rep.SetState(core.StateActive, "Downloading via SFTP")
	}

	offset := resumeOffset
	start := time.Now()
	lastTick := start
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, eof, rErr := sc.readChunk(handle, offset, chunkSize)
		if rErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return rErr
		}
		if len(data) > 0 {
			if rep != nil && rep.Limiter() != nil {
				if lErr := rep.Limiter().WaitN(ctx, len(data)); lErr != nil {
					return lErr
				}
			}
			if _, wErr := out.Write(data); wErr != nil {
				return wErr
			}
			offset += uint64(len(data))
			now := time.Now()
			if rep != nil && now.Sub(lastTick) >= 100*time.Millisecond {
				elapsed := now.Sub(start).Seconds()
				var speed int64
				if elapsed > 0 {
					speed = int64(float64(offset-resumeOffset) / elapsed)
				}
				rep.UpdateProgress(int64(offset), speed, 1, 0, progressBucketsFor(int64(offset), int64(totalBytes)), "SFTP transfer")
				lastTick = now
			}
		}
		if eof || len(data) == 0 {
			break
		}
	}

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
		finalTotal := int64(totalBytes)
		if int64(offset) > finalTotal {
			finalTotal = int64(offset)
		}
		rep.SetResolvedTarget(filepath.Base(finalDest), finalDest, finalTotal, true)
		rep.UpdateProgress(int64(offset), 0, 0, 0, fullBuckets(), "Completed")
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
		return nil, fmt.Errorf("sftp: locate known_hosts: %w", err)
	}
	khPath := filepath.Join(home, ".ssh", "known_hosts")
	cb, err := knownhosts.New(khPath)
	if err != nil {
		return nil, fmt.Errorf("sftp: load %s: %w", khPath, err)
	}
	return cb, nil
}

type sftpConn struct {
	r      io.Reader
	w      io.Writer
	nextID uint32
}

func (s *sftpConn) sendPacket(pktType byte, payload []byte) error {
	pktLen := uint32(1 + len(payload))
	var hdr [5]byte
	binary.BigEndian.PutUint32(hdr[0:4], pktLen)
	hdr[4] = pktType
	if _, err := s.w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		_, err := s.w.Write(payload)
		return err
	}
	return nil
}

func (s *sftpConn) readPacket() (byte, []byte, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(s.r, lenBuf[:]); err != nil {
		return 0, nil, err
	}
	pktLen := binary.BigEndian.Uint32(lenBuf[:])
	if pktLen < 1 || pktLen > maxPacketBytes {
		return 0, nil, fmt.Errorf("sftp: invalid packet length %d", pktLen)
	}
	buf := make([]byte, pktLen)
	if _, err := io.ReadFull(s.r, buf); err != nil {
		return 0, nil, err
	}
	return buf[0], buf[1:], nil
}

func (s *sftpConn) allocID() uint32 {
	s.nextID++
	return s.nextID
}

func (s *sftpConn) init() error {
	var ver [4]byte
	binary.BigEndian.PutUint32(ver[:], 3)
	if err := s.sendPacket(fxpInit, ver[:]); err != nil {
		return err
	}
	typ, payload, err := s.readPacket()
	if err != nil {
		return err
	}
	if typ != fxpVersion || len(payload) < 4 {
		return fmt.Errorf("sftp: unexpected init reply type %d", typ)
	}
	return nil
}

func (s *sftpConn) statSize(remotePath string) (uint64, bool) {
	id := s.allocID()
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.BigEndian, id)
	writeSSHString(&buf, remotePath)
	if err := s.sendPacket(fxpStat, buf.Bytes()); err != nil {
		return 0, false
	}
	typ, payload, err := s.readPacket()
	if err != nil || typ != fxpAttrs || len(payload) < 8 {
		return 0, false
	}
	flags := binary.BigEndian.Uint32(payload[4:8])
	if flags&attrSize == 0 || len(payload) < 16 {
		return 0, false
	}
	return binary.BigEndian.Uint64(payload[8:16]), true
}

func (s *sftpConn) openRead(remotePath string) ([]byte, error) {
	id := s.allocID()
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.BigEndian, id)
	writeSSHString(&buf, remotePath)
	_ = binary.Write(&buf, binary.BigEndian, fxfRead)
	_ = binary.Write(&buf, binary.BigEndian, uint32(0)) // empty attrs
	if err := s.sendPacket(fxpOpen, buf.Bytes()); err != nil {
		return nil, err
	}
	typ, payload, err := s.readPacket()
	if err != nil {
		return nil, err
	}
	if typ == fxpStatus {
		return nil, parseStatusError(payload)
	}
	if typ != fxpHandle || len(payload) < 8 {
		return nil, fmt.Errorf("sftp: unexpected open reply type %d", typ)
	}
	hLen := binary.BigEndian.Uint32(payload[4:8])
	if int(8+hLen) > len(payload) {
		return nil, errors.New("sftp: truncated handle")
	}
	return append([]byte(nil), payload[8:8+hLen]...), nil
}

func (s *sftpConn) readChunk(handle []byte, offset uint64, length uint32) ([]byte, bool, error) {
	id := s.allocID()
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.BigEndian, id)
	_ = binary.Write(&buf, binary.BigEndian, uint32(len(handle)))
	buf.Write(handle)
	_ = binary.Write(&buf, binary.BigEndian, offset)
	_ = binary.Write(&buf, binary.BigEndian, length)
	if err := s.sendPacket(fxpRead, buf.Bytes()); err != nil {
		return nil, false, err
	}
	typ, payload, err := s.readPacket()
	if err != nil {
		return nil, false, err
	}
	if typ == fxpStatus {
		if len(payload) >= 8 && binary.BigEndian.Uint32(payload[4:8]) == fxEOF {
			return nil, true, nil
		}
		return nil, false, parseStatusError(payload)
	}
	if typ != fxpData || len(payload) < 8 {
		return nil, false, fmt.Errorf("sftp: unexpected read reply type %d", typ)
	}
	dLen := binary.BigEndian.Uint32(payload[4:8])
	if int(8+dLen) > len(payload) {
		return nil, false, errors.New("sftp: truncated data chunk")
	}
	return payload[8 : 8+dLen], false, nil
}

func (s *sftpConn) closeHandle(handle []byte) {
	id := s.allocID()
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.BigEndian, id)
	_ = binary.Write(&buf, binary.BigEndian, uint32(len(handle)))
	buf.Write(handle)
	_ = s.sendPacket(fxpClose, buf.Bytes())
	_, _, _ = s.readPacket()
}

func writeSSHString(b *bytes.Buffer, s string) {
	_ = binary.Write(b, binary.BigEndian, uint32(len(s)))
	b.WriteString(s)
}

func parseStatusError(payload []byte) error {
	if len(payload) < 8 {
		return errors.New("sftp: malformed status reply")
	}
	code := binary.BigEndian.Uint32(payload[4:8])
	if code == fxOK {
		return nil
	}
	msg := ""
	if len(payload) >= 12 {
		mLen := binary.BigEndian.Uint32(payload[8:12])
		if int(12+mLen) <= len(payload) {
			msg = string(payload[12 : 12+mLen])
		}
	}
	if msg != "" {
		return fmt.Errorf("sftp: status %d: %s", code, msg)
	}
	return fmt.Errorf("sftp: status %d", code)
}

func isAuthError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "unable to authenticate")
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
