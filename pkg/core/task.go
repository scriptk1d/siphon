// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package core

import (
	"context"
	"time"
)

// ProtocolKind enumerates transport drivers registered in the transfer kernel.
type ProtocolKind string

const (
	ProtocolSegmentedHTTP ProtocolKind = "http-segmented"
	ProtocolStreamMux     ProtocolKind = "stream-mux"
	ProtocolBitTorrent    ProtocolKind = "bittorrent"
	ProtocolSiteMirror    ProtocolKind = "site-mirror"
	ProtocolFTP           ProtocolKind = "ftp"
	ProtocolTFTP          ProtocolKind = "tftp"
	ProtocolSFTP          ProtocolKind = "sftp"
	ProtocolWebDAV        ProtocolKind = "webdav"
	ProtocolMetalink      ProtocolKind = "metalink"
	ProtocolS3            ProtocolKind = "s3"
	ProtocolIPFS          ProtocolKind = "ipfs"
	ProtocolSCP           ProtocolKind = "scp"
)

// TaskState represents the lifecycle state of a managed transfer job.
type TaskState string

const (
	StateQueued    TaskState = "queued"
	StateProbing   TaskState = "probing"
	StateActive    TaskState = "active"
	StateVerifying TaskState = "verifying"
	StateSeeding   TaskState = "seeding"
	StatePaused    TaskState = "paused"
	StateCompleted TaskState = "completed"
	StateCanceled  TaskState = "canceled"
	StateFailed    TaskState = "failed"
)

// TaskSpec describes an incoming transfer, torrent, stream, or site-mirroring submission.
type TaskSpec struct {
	ID             string            `json:"id"`
	URI            string            `json:"uri"`
	Mirrors        []string          `json:"mirrors,omitempty"`
	Protocol       ProtocolKind      `json:"protocol"`
	SaveDir        string            `json:"save_dir"`
	FileName       string            `json:"file_name,omitempty"`
	MaxConnections int               `json:"max_connections"`
	MaxDepth       int               `json:"max_depth,omitempty"`
	MaxPages       int               `json:"max_pages,omitempty"`
	BundleArchive  bool              `json:"bundle_archive,omitempty"`
	ExpectedSHA256 string            `json:"expected_sha256,omitempty"`
	AuthProfileID  string            `json:"auth_profile_id,omitempty"`
	EphemeralHdrs  map[string]string `json:"ephemeral_headers,omitempty"`
	SelectedFiles  []int             `json:"selected_files,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
}

// TaskStatusSnapshot provides a serializable live view of a task for IPC clients and Workbench UI.
type TaskStatusSnapshot struct {
	Spec           TaskSpec      `json:"spec"`
	State          TaskState     `json:"state"`
	ResolvedName   string        `json:"resolved_name"`
	DestPath       string        `json:"dest_path"`
	BytesDone      int64         `json:"bytes_done"`
	BytesTotal     int64         `json:"bytes_total"`
	SpeedBPS       int64         `json:"speed_bps"`
	ActiveWorkers  int           `json:"active_workers"`
	StealCount     int           `json:"steal_count"`
	Resumable      bool          `json:"resumable"`
	AuthExpired    bool          `json:"auth_expired"`
	ComputedSHA256 string        `json:"computed_sha256,omitempty"`
	Detail         string        `json:"detail,omitempty"`
	ErrorMsg       string        `json:"error_msg,omitempty"`
	Buckets        []BucketState `json:"buckets,omitempty"`
	UpdatedAt      time.Time     `json:"updated_at"`
}

// ProgressReporter lets a TransportDriver push live progress and bitmap updates back into Manager.
type ProgressReporter interface {
	SetResolvedTarget(fileName, destPath string, totalBytes int64, resumable bool)
	UpdateProgress(bytesDone, speedBPS int64, activeWorkers, stealCount int, buckets []BucketState, detail string)
	SetState(st TaskState, detail string)
	MarkAuthExpired(msg string)
	Limiter() *RateLimiter
}

// TransportDriver is implemented by independent protocol packages to execute transfers.
type TransportDriver interface {
	Kind() ProtocolKind
	Supports(uri string) bool
	Execute(ctx context.Context, spec TaskSpec, rep ProgressReporter) error
}
