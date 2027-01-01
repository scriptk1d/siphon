// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package tftp

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/scriptk1d/siphon/pkg/core"
)

const (
	defaultTFTPPort   = "69"
	defaultBlockSize  = 512
	preferredBlkSize  = 1468
	maxRetries        = 5
	packetReadTimeout = 2 * time.Second
	progressBuckets   = 64

	opRRQ   uint16 = 1
	opDATA  uint16 = 3
	opACK   uint16 = 4
	opERROR uint16 = 5
	opOACK  uint16 = 6
)

// Driver implements Pure-Go TFTP downloads (RFC 1350 + RFC 2347/2348/2349 blksize/tsize).
type Driver struct{}

// NewDriver constructs a TFTP transport driver.
func NewDriver() *Driver { return &Driver{} }

// Kind identifies this driver inside the transfer kernel.
func (d *Driver) Kind() core.ProtocolKind { return core.ProtocolTFTP }

// Supports matches tftp:// URIs.
func (d *Driver) Supports(uri string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(uri)), "tftp://")
}

// Execute fetches the remote file over UDP TFTP with optional blksize/tsize negotiation,
// automatic fallback to 512-byte RFC 1350 blocks, packet retry, rate limiting, and progress.
func (d *Driver) Execute(ctx context.Context, spec core.TaskSpec, rep core.ProgressReporter) error {
	u, err := url.Parse(strings.TrimSpace(spec.URI))
	if err != nil {
		return fmt.Errorf("tftp: invalid URI: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "tftp") {
		return fmt.Errorf("tftp: unsupported scheme %q", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("tftp: missing host")
	}
	port := u.Port()
	if port == "" {
		port = defaultTFTPPort
	}
	remotePath := strings.TrimPrefix(u.Path, "/")
	if remotePath == "" {
		return errors.New("tftp: missing remote file path")
	}
	if strings.ContainsRune(remotePath, '\x00') {
		return errors.New("tftp: invalid null byte in path")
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

	raddr, err := net.ResolveUDPAddr("udp", net.JoinHostPort(host, port))
	if err != nil {
		return fmt.Errorf("tftp: resolve %s: %w", host, err)
	}
	conn, err := net.ListenUDP("udp", nil)
	if err != nil {
		return fmt.Errorf("tftp: listen udp: %w", err)
	}
	defer conn.Close()

	out, err := os.OpenFile(partPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if out != nil {
			_ = out.Close()
			_ = os.Remove(partPath)
		}
	}()

	if rep != nil {
		rep.SetState(core.StateProbing, fmt.Sprintf("Requesting %s", remotePath))
	}

	rrq := buildRRQ(remotePath, preferredBlkSize)
	if _, err := conn.WriteToUDP(rrq, raddr); err != nil {
		return fmt.Errorf("tftp: send RRQ: %w", err)
	}

	blkSize := defaultBlockSize
	var totalBytes int64
	var expectedBlock uint16 = 1
	var done int64
	var serverAddr *net.UDPAddr
	lastPkt := rrq
	buf := make([]byte, preferredBlkSize+64)
	start := time.Now()
	lastTick := start
	retries := 0

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		_ = conn.SetReadDeadline(time.Now().Add(packetReadTimeout))
		n, addr, rErr := conn.ReadFromUDP(buf)
		if rErr != nil {
			var ne net.Error
			if errors.As(rErr, &ne) && ne.Timeout() {
				retries++
				if retries > maxRetries {
					return errors.New("tftp: timed out waiting for server response")
				}
				target := serverAddr
				if target == nil {
					target = raddr
				}
				if _, wErr := conn.WriteToUDP(lastPkt, target); wErr != nil {
					return wErr
				}
				continue
			}
			return fmt.Errorf("tftp: read UDP: %w", rErr)
		}
		if n < 4 {
			continue
		}
		retries = 0
		if serverAddr == nil {
			serverAddr = addr
		} else if addr.Port != serverAddr.Port || !addr.IP.Equal(serverAddr.IP) {
			continue
		}

		op := binary.BigEndian.Uint16(buf[:2])
		switch op {
		case opERROR:
			errCode := binary.BigEndian.Uint16(buf[2:4])
			errMsg := strings.TrimRight(string(buf[4:n]), "\x00")
			return fmt.Errorf("tftp: server error %d: %s", errCode, errMsg)

		case opOACK:
			bs, ts := parseOACK(buf[2:n])
			if bs > 0 && bs <= preferredBlkSize {
				blkSize = bs
			}
			if ts > 0 {
				totalBytes = ts
			}
			if rep != nil {
				rep.SetResolvedTarget(fileName, destPath, totalBytes, false)
				rep.SetState(core.StateActive, "Downloading via TFTP")
			}
			ack := buildACK(0)
			lastPkt = ack
			if _, err := conn.WriteToUDP(ack, serverAddr); err != nil {
				return err
			}

		case opDATA:
			blockNum := binary.BigEndian.Uint16(buf[2:4])
			payload := buf[4:n]
			if blockNum != expectedBlock {
				// Re-ACK last received block on duplicate packet.
				if blockNum == expectedBlock-1 {
					_, _ = conn.WriteToUDP(buildACK(blockNum), serverAddr)
				}
				continue
			}
			if len(payload) > 0 {
				if rep != nil && rep.Limiter() != nil {
					if lErr := rep.Limiter().WaitN(ctx, len(payload)); lErr != nil {
						return lErr
					}
				}
				if _, wErr := out.Write(payload); wErr != nil {
					return wErr
				}
				done += int64(len(payload))
			}
			ack := buildACK(blockNum)
			lastPkt = ack
			if _, err := conn.WriteToUDP(ack, serverAddr); err != nil {
				return err
			}
			expectedBlock++

			if rep != nil {
				now := time.Now()
				if expectedBlock == 2 {
					rep.SetResolvedTarget(fileName, destPath, totalBytes, false)
					rep.SetState(core.StateActive, "Downloading via TFTP")
				}
				if now.Sub(lastTick) >= 100*time.Millisecond {
					elapsed := now.Sub(start).Seconds()
					var speed int64
					if elapsed > 0 {
						speed = int64(float64(done) / elapsed)
					}
					rep.UpdateProgress(done, speed, 1, 0, progressBucketsFor(done, totalBytes), "TFTP transfer")
					lastTick = now
				}
			}

			if len(payload) < blkSize {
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
					finalTotal := totalBytes
					if done > finalTotal {
						finalTotal = done
					}
					rep.SetResolvedTarget(filepath.Base(finalDest), finalDest, finalTotal, false)
					rep.UpdateProgress(done, 0, 0, 0, fullBuckets(), "Completed")
				}
				return nil
			}
		}
	}
}

func buildRRQ(filename string, blkSize int) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, opRRQ)
	b.WriteString(filename)
	b.WriteByte(0)
	b.WriteString("octet")
	b.WriteByte(0)
	b.WriteString("blksize")
	b.WriteByte(0)
	b.WriteString(strconv.Itoa(blkSize))
	b.WriteByte(0)
	b.WriteString("tsize")
	b.WriteByte(0)
	b.WriteString("0")
	b.WriteByte(0)
	return b.Bytes()
}

func buildACK(block uint16) []byte {
	var pkt [4]byte
	binary.BigEndian.PutUint16(pkt[0:2], opACK)
	binary.BigEndian.PutUint16(pkt[2:4], block)
	return pkt[:]
}

func parseOACK(raw []byte) (blkSize int, tsize int64) {
	parts := bytes.Split(raw, []byte{0})
	for i := 0; i+1 < len(parts); i += 2 {
		k := strings.ToLower(string(parts[i]))
		v := string(parts[i+1])
		switch k {
		case "blksize":
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				blkSize = n
			}
		case "tsize":
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
				tsize = n
			}
		}
	}
	return blkSize, tsize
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
