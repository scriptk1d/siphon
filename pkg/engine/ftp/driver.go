// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package ftp

import (
	"bufio"
	"context"
	"crypto/tls"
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

	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/core"
)

const (
	defaultFTPPort  = "21"
	defaultFTPSPort = "990"
	ioTimeout       = 25 * time.Second
	maxReplyLines   = 128
	progressBuckets = 64
)

// Driver implements Pure-Go FTP and FTPS downloads (RFC 959, 2428, 3659, 4217).
type Driver struct {
	Vault     *authvault.Vault
	TLSConfig *tls.Config
}

// NewDriver constructs an FTP/FTPS transport driver wired to the optional AuthVault.
func NewDriver(vault *authvault.Vault) *Driver {
	return &Driver{Vault: vault}
}

// Kind identifies this driver inside the transfer kernel.
func (d *Driver) Kind() core.ProtocolKind { return core.ProtocolFTP }

// Supports matches ftp:// and ftps:// URIs.
func (d *Driver) Supports(uri string) bool {
	u := strings.ToLower(strings.TrimSpace(uri))
	return strings.HasPrefix(u, "ftp://") || strings.HasPrefix(u, "ftps://")
}

// Execute downloads the remote FTP/FTPS resource with EPSV/PASV negotiation,
// optional explicit TLS upgrade, REST resume support, rate limiting, and progress updates.
func (d *Driver) Execute(ctx context.Context, spec core.TaskSpec, rep core.ProgressReporter) error {
	u, err := url.Parse(strings.TrimSpace(spec.URI))
	if err != nil {
		return fmt.Errorf("ftp: invalid URI: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "ftp" && scheme != "ftps" {
		return fmt.Errorf("ftp: unsupported scheme %q", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("ftp: missing host")
	}
	port := u.Port()
	if port == "" {
		if scheme == "ftps" {
			port = defaultFTPSPort
		} else {
			port = defaultFTPPort
		}
	}
	remotePath := u.EscapedPath()
	if remotePath == "" || remotePath == "/" {
		return errors.New("ftp: missing remote file path")
	}
	if unescaped, uErr := url.PathUnescape(remotePath); uErr == nil {
		remotePath = unescaped
	}
	if hasCRLF(remotePath) || hasCRLF(host) {
		return errors.New("ftp: invalid control characters in target")
	}

	user, pass := d.resolveCredentials(u, host, remotePath, spec.AuthProfileID)
	if hasCRLF(user) || hasCRLF(pass) {
		return errors.New("ftp: invalid control characters in credentials")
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

	var resumeOffset int64
	if st, sErr := os.Stat(partPath); sErr == nil && !st.IsDir() {
		resumeOffset = st.Size()
	}

	if rep != nil {
		rep.SetState(core.StateProbing, fmt.Sprintf("Connecting to %s", host))
	}

	ctrl, err := d.dialControl(ctx, host, port, scheme == "ftps")
	if err != nil {
		return err
	}
	defer ctrl.close()

	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-ctx.Done():
			ctrl.forceClose()
		case <-stopWatch:
		}
	}()

	code, msg, err := ctrl.readReply()
	if err != nil {
		return fmt.Errorf("ftp: greeting: %w", err)
	}
	if code/100 != 2 {
		return fmt.Errorf("ftp: unexpected greeting %d %s", code, msg)
	}

	useTLS := scheme == "ftps"
	if useTLS && !ctrl.isTLS() {
		if err := ctrl.upgradeExplicitTLS(host, d.tlsConfig(host)); err != nil {
			return err
		}
	}

	if err := ctrl.login(user, pass); err != nil {
		if isAuthError(err) && rep != nil {
			rep.MarkAuthExpired(err.Error())
		}
		return err
	}

	if useTLS {
		if c, m, err := ctrl.cmd("PBSZ 0"); err != nil || c/100 != 2 {
			return fmt.Errorf("ftp: PBSZ 0 failed: %d %s (%v)", c, m, err)
		}
		if c, m, err := ctrl.cmd("PROT P"); err != nil || c/100 != 2 {
			return fmt.Errorf("ftp: PROT P failed: %d %s (%v)", c, m, err)
		}
	}

	if c, m, err := ctrl.cmd("TYPE I"); err != nil || c/100 != 2 {
		return fmt.Errorf("ftp: TYPE I failed: %d %s (%v)", c, m, err)
	}

	var totalBytes int64 = -1
	if c, m, err := ctrl.cmd("SIZE " + remotePath); err == nil && c == 213 {
		if n, pErr := strconv.ParseInt(strings.TrimSpace(m), 10, 64); pErr == nil && n >= 0 {
			totalBytes = n
		}
	}

	if resumeOffset > 0 && totalBytes >= 0 && resumeOffset >= totalBytes {
		if resumeOffset == totalBytes {
			if err := os.Rename(partPath, destPath); err != nil {
				return err
			}
			if rep != nil {
				rep.SetResolvedTarget(fileName, destPath, totalBytes, true)
				rep.UpdateProgress(totalBytes, 0, 0, 0, fullBuckets(), "Completed")
			}
			return nil
		}
		resumeOffset = 0
		_ = os.Remove(partPath)
	}

	dataConn, err := ctrl.openPassive(ctx, host, useTLS, d.tlsConfig(host))
	if err != nil {
		return err
	}
	defer dataConn.Close()

	go func() {
		select {
		case <-ctx.Done():
			_ = dataConn.Close()
		case <-stopWatch:
		}
	}()

	resumable := false
	if resumeOffset > 0 {
		c, _, rErr := ctrl.cmd(fmt.Sprintf("REST %d", resumeOffset))
		if rErr == nil && c == 350 {
			resumable = true
		} else {
			resumeOffset = 0
		}
	}

	c, m, err := ctrl.cmd("RETR " + remotePath)
	if err != nil {
		return err
	}
	if c != 150 && c != 125 {
		if c == 530 && rep != nil {
			rep.MarkAuthExpired(fmt.Sprintf("ftp: %d %s", c, m))
		}
		return fmt.Errorf("ftp: RETR failed: %d %s", c, m)
	}

	flags := os.O_CREATE | os.O_WRONLY
	if resumeOffset > 0 && resumable {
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
		rep.SetResolvedTarget(fileName, destPath, maxInt64(totalBytes, 0), true)
		rep.SetState(core.StateActive, "Downloading via FTP")
	}

	buf := make([]byte, 64*1024)
	done := resumeOffset
	start := time.Now()
	lastTick := start
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		_ = dataConn.SetReadDeadline(time.Now().Add(ioTimeout))
		n, rErr := dataConn.Read(buf)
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
					speed = int64(float64(done-resumeOffset) / elapsed)
				}
				rep.UpdateProgress(done, speed, 1, 0, progressBucketsFor(done, totalBytes), "FTP transfer")
				lastTick = now
			}
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) {
				break
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("ftp: data read: %w", rErr)
		}
	}

	_ = dataConn.Close()
	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	out = nil

	if code, msg, rErr := ctrl.readReply(); rErr != nil {
		return fmt.Errorf("ftp: completion reply: %w", rErr)
	} else if code/100 != 2 {
		return fmt.Errorf("ftp: transfer failed: %d %s", code, msg)
	}

	finalDest := destPath
	if _, sErr := os.Stat(finalDest); sErr == nil {
		finalDest = core.UniqueDestPath(destPath, nil)
	}
	if err := os.Rename(partPath, finalDest); err != nil {
		return err
	}
	_, _, _ = ctrl.cmd("QUIT")
	if rep != nil {
		finalTotal := maxInt64(totalBytes, done)
		rep.SetResolvedTarget(filepath.Base(finalDest), finalDest, finalTotal, true)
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
	return "anonymous", "siphon@localhost"
}

func (d *Driver) tlsConfig(serverName string) *tls.Config {
	if d.TLSConfig != nil {
		cp := d.TLSConfig.Clone()
		if cp.ServerName == "" {
			cp.ServerName = serverName
		}
		return cp
	}
	return &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12}
}

type controlConn struct {
	conn net.Conn
	r    *bufio.Reader
	tls  bool
}

func (d *Driver) dialControl(ctx context.Context, host, port string, implicitTLS bool) (*controlConn, error) {
	addr := net.JoinHostPort(host, port)
	dialer := &net.Dialer{Timeout: ioTimeout}
	raw, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("ftp: dial %s: %w", addr, err)
	}
	if implicitTLS && port == defaultFTPSPort {
		tc := tls.Client(raw, d.tlsConfig(host))
		_ = tc.SetDeadline(time.Now().Add(ioTimeout))
		if err := tc.HandshakeContext(ctx); err != nil {
			_ = tc.Close()
			return nil, fmt.Errorf("ftp: TLS handshake: %w", err)
		}
		return &controlConn{conn: tc, r: bufio.NewReader(tc), tls: true}, nil
	}
	return &controlConn{conn: raw, r: bufio.NewReader(raw)}, nil
}

func (c *controlConn) isTLS() bool { return c.tls }

func (c *controlConn) close() {
	if c.conn != nil {
		_ = c.conn.Close()
	}
}

func (c *controlConn) forceClose() { c.close() }

func (c *controlConn) upgradeExplicitTLS(host string, cfg *tls.Config) error {
	code, msg, err := c.cmd("AUTH TLS")
	if err != nil {
		return err
	}
	if code != 234 {
		return fmt.Errorf("ftp: AUTH TLS rejected: %d %s", code, msg)
	}
	tc := tls.Client(c.conn, cfg)
	_ = tc.SetDeadline(time.Now().Add(ioTimeout))
	if err := tc.Handshake(); err != nil {
		return fmt.Errorf("ftp: AUTH TLS handshake: %w", err)
	}
	c.conn = tc
	c.r = bufio.NewReader(tc)
	c.tls = true
	return nil
}

func (c *controlConn) cmd(line string) (int, string, error) {
	_ = c.conn.SetWriteDeadline(time.Now().Add(ioTimeout))
	if _, err := io.WriteString(c.conn, line+"\r\n"); err != nil {
		return 0, "", err
	}
	return c.readReply()
}

func (c *controlConn) readReply() (int, string, error) {
	_ = c.conn.SetReadDeadline(time.Now().Add(ioTimeout))
	first, err := c.r.ReadString('\n')
	if err != nil {
		return 0, "", err
	}
	first = strings.TrimRight(first, "\r\n")
	if len(first) < 3 {
		return 0, first, fmt.Errorf("ftp: short reply %q", first)
	}
	code, err := strconv.Atoi(first[:3])
	if err != nil {
		return 0, first, fmt.Errorf("ftp: invalid reply code %q", first)
	}
	if len(first) == 3 || first[3] != '-' {
		return code, strings.TrimSpace(first[3:]), nil
	}
	prefix := first[:3] + " "
	var lines []string
	lines = append(lines, strings.TrimSpace(first[4:]))
	for i := 0; i < maxReplyLines; i++ {
		_ = c.conn.SetReadDeadline(time.Now().Add(ioTimeout))
		ln, rErr := c.r.ReadString('\n')
		if rErr != nil {
			return code, strings.Join(lines, "\n"), rErr
		}
		ln = strings.TrimRight(ln, "\r\n")
		if strings.HasPrefix(ln, prefix) {
			lines = append(lines, strings.TrimSpace(ln[4:]))
			return code, strings.Join(lines, "\n"), nil
		}
		lines = append(lines, strings.TrimSpace(ln))
	}
	return code, strings.Join(lines, "\n"), errors.New("ftp: multi-line reply exceeded limit")
}

func (c *controlConn) login(user, pass string) error {
	code, msg, err := c.cmd("USER " + user)
	if err != nil {
		return err
	}
	switch code {
	case 230:
		return nil
	case 331:
		pCode, pMsg, pErr := c.cmd("PASS " + pass)
		if pErr != nil {
			return pErr
		}
		if pCode != 230 {
			return fmt.Errorf("ftp: login rejected %d %s", pCode, pMsg)
		}
		return nil
	default:
		return fmt.Errorf("ftp: USER rejected %d %s", code, msg)
	}
}

func (c *controlConn) openPassive(ctx context.Context, host string, useTLS bool, tlsCfg *tls.Config) (net.Conn, error) {
	var dataAddr string
	if code, msg, err := c.cmd("EPSV"); err == nil && code == 229 {
		if port, pErr := parseEPSVPort(msg); pErr == nil {
			dataAddr = net.JoinHostPort(host, strconv.Itoa(port))
		}
	}
	if dataAddr == "" {
		code, msg, err := c.cmd("PASV")
		if err != nil {
			return nil, err
		}
		if code != 227 {
			return nil, fmt.Errorf("ftp: PASV failed: %d %s", code, msg)
		}
		addr, pErr := parsePASVAddr(msg)
		if pErr != nil {
			return nil, pErr
		}
		dataAddr = addr
	}

	dialer := &net.Dialer{Timeout: ioTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", dataAddr)
	if err != nil {
		return nil, fmt.Errorf("ftp: data dial %s: %w", dataAddr, err)
	}
	if useTLS {
		tc := tls.Client(conn, tlsCfg)
		_ = tc.SetDeadline(time.Now().Add(ioTimeout))
		if err := tc.HandshakeContext(ctx); err != nil {
			_ = tc.Close()
			return nil, fmt.Errorf("ftp: data TLS handshake: %w", err)
		}
		return tc, nil
	}
	return conn, nil
}

func parseEPSVPort(reply string) (int, error) {
	start := strings.Index(reply, "(|||")
	if start < 0 {
		return 0, fmt.Errorf("ftp: malformed EPSV reply %q", reply)
	}
	rest := reply[start+4:]
	end := strings.Index(rest, "|)")
	if end < 0 {
		return 0, fmt.Errorf("ftp: malformed EPSV reply %q", reply)
	}
	port, err := strconv.Atoi(rest[:end])
	if err != nil || port <= 0 || port > 65535 {
		return 0, fmt.Errorf("ftp: invalid EPSV port %q", rest[:end])
	}
	return port, nil
}

func parsePASVAddr(reply string) (string, error) {
	start := strings.IndexByte(reply, '(')
	end := strings.LastIndexByte(reply, ')')
	if start < 0 || end <= start {
		return "", fmt.Errorf("ftp: malformed PASV reply %q", reply)
	}
	parts := strings.Split(reply[start+1:end], ",")
	if len(parts) != 6 {
		return "", fmt.Errorf("ftp: malformed PASV tuple %q", reply[start+1:end])
	}
	nums := make([]int, 6)
	for i, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n < 0 || n > 255 {
			return "", fmt.Errorf("ftp: invalid PASV octet %q", p)
		}
		nums[i] = n
	}
	ip := fmt.Sprintf("%d.%d.%d.%d", nums[0], nums[1], nums[2], nums[3])
	port := nums[4]*256 + nums[5]
	if port <= 0 || port > 65535 {
		return "", fmt.Errorf("ftp: invalid PASV port %d", port)
	}
	return net.JoinHostPort(ip, strconv.Itoa(port)), nil
}

func hasCRLF(s string) bool {
	return strings.ContainsAny(s, "\r\n\x00")
}

func isAuthError(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "530") || strings.Contains(strings.ToLower(s), "login rejected")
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

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
