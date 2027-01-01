// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package workbench

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/scriptk1d/nothing/desktop"
	"github.com/scriptk1d/nothing/feedback"

	"github.com/scriptk1d/siphon/pkg/bridge"
	"github.com/scriptk1d/siphon/pkg/core"
)

const maxClipboardInspectBytes = 64 * 1024

var clipboardDownloadExts = []string{
	".zip", ".tar.gz", ".tgz", ".tar.zst", ".tar.xz", ".tar.bz2", ".7z", ".rar",
	".iso", ".img", ".dmg", ".pkg", ".deb", ".rpm", ".exe", ".msi", ".appimage", ".apk",
	".torrent", ".m3u8", ".mpd",
	".mp4", ".mkv", ".webm", ".mov", ".avi", ".flv", ".m4v",
	".mp3", ".flac", ".wav", ".aac", ".ogg", ".opus", ".m4a",
	".pdf", ".epub",
}

// ExtractClipboardDownloadURIs scans clipboard text and returns deduplicated downloadable links
// (magnet URIs, siphon:// URIs, or direct file/stream HTTP(S) links), ignoring ordinary web pages.
func ExtractClipboardDownloadURIs(raw string) []string {
	if len(raw) == 0 || len(raw) > maxClipboardInspectBytes {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	for _, token := range strings.Fields(raw) {
		cand := strings.Trim(token, "\"'<>()[]{}")
		if cand == "" {
			continue
		}
		lower := strings.ToLower(cand)
		switch {
		case strings.HasPrefix(lower, "magnet:?xt=urn:"):
			if _, ok := seen[cand]; !ok {
				seen[cand] = struct{}{}
				out = append(out, cand)
			}
		case strings.HasPrefix(lower, "siphon://"):
			if spec, err := bridge.ParseSiphonURI(cand); err == nil && spec.URI != "" {
				if _, ok := seen[spec.URI]; !ok {
					seen[spec.URI] = struct{}{}
					out = append(out, spec.URI)
				}
			}
		case strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "ftp://") || strings.HasPrefix(lower, "ftps://") || strings.HasPrefix(lower, "tftp://") || strings.HasPrefix(lower, "sftp://") || strings.HasPrefix(lower, "dav://") || strings.HasPrefix(lower, "davs://") || strings.HasPrefix(lower, "webdav://") || strings.HasPrefix(lower, "webdavs://") || strings.HasPrefix(lower, "s3://") || strings.HasPrefix(lower, "ipfs://") || strings.HasPrefix(lower, "ipns://") || strings.HasPrefix(lower, "scp://"):
			u, err := url.Parse(cand)
			if err != nil || u.Host == "" {
				continue
			}
			cleanPath := strings.ToLower(u.Path)
			matched := false
			for _, ext := range clipboardDownloadExts {
				if strings.HasSuffix(cleanPath, ext) {
					matched = true
					break
				}
			}
			if matched {
				if _, ok := seen[cand]; !ok {
					seen[cand] = struct{}{}
					out = append(out, cand)
				}
			}
		}
	}
	return out
}

// clipboardTracker deduplicates OS clipboard notifications and suppresses self-initiated copies.
type clipboardTracker struct {
	mu       sync.Mutex
	seen     map[string]struct{}
	selfText string
	stopFn   func()
}

func newClipboardTracker() *clipboardTracker {
	return &clipboardTracker{seen: make(map[string]struct{})}
}

func (ct *clipboardTracker) markSelfCopy(text string) {
	if ct == nil {
		return
	}
	ct.mu.Lock()
	ct.selfText = strings.TrimSpace(text)
	for _, u := range ExtractClipboardDownloadURIs(text) {
		ct.seen[u] = struct{}{}
	}
	ct.mu.Unlock()
}

func (ct *clipboardTracker) filterUnseen(raw string, existingTasks []core.TaskStatusSnapshot) []string {
	if ct == nil {
		return nil
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	candidates := ExtractClipboardDownloadURIs(trimmed)
	if len(candidates) == 0 {
		return nil
	}
	inQueue := make(map[string]struct{}, len(existingTasks))
	for _, t := range existingTasks {
		inQueue[t.Spec.URI] = struct{}{}
	}

	ct.mu.Lock()
	defer ct.mu.Unlock()
	if trimmed == ct.selfText {
		return nil
	}
	var fresh []string
	for _, u := range candidates {
		if _, already := ct.seen[u]; already {
			continue
		}
		ct.seen[u] = struct{}{}
		if _, queued := inQueue[u]; queued {
			continue
		}
		fresh = append(fresh, u)
	}
	// Cap seen map growth over multi-day tray sessions.
	if len(ct.seen) > 512 {
		ct.seen = make(map[string]struct{}, len(fresh))
		for _, u := range fresh {
			ct.seen[u] = struct{}{}
		}
	}
	return fresh
}

// StartClipboardWatcher attaches an event-driven OS clipboard listener that offers one-click download capture.
func (a *App) StartClipboardWatcher() {
	if a == nil || a.Svc == nil {
		return
	}
	if a.Svc.clipTracker == nil {
		a.Svc.clipTracker = newClipboardTracker()
	}
	// Seed current clipboard content so startup does not prompt for stale links.
	a.Svc.clipTracker.markSelfCopy(desktop.Clipboard.ReadText())

	off := desktop.Clipboard.OnChanged(func() {
		if a.Svc.ClipWatchSig == nil || !a.Svc.ClipWatchSig.Peek() {
			return
		}
		text := desktop.Clipboard.ReadText()
		fresh := a.Svc.clipTracker.filterUnseen(text, a.Svc.Mgr.List())
		if len(fresh) == 0 {
			return
		}
		a.Svc.EnqueueUI(func() {
			a.onClipboardLinksDetected(fresh)
		})
	})
	a.Svc.clipTracker.mu.Lock()
	a.Svc.clipTracker.stopFn = off
	a.Svc.clipTracker.mu.Unlock()
}

// StopClipboardWatcher unregisters the OS clipboard listener if active.
func (a *App) StopClipboardWatcher() {
	if a == nil || a.Svc == nil || a.Svc.clipTracker == nil {
		return
	}
	a.Svc.clipTracker.mu.Lock()
	off := a.Svc.clipTracker.stopFn
	a.Svc.clipTracker.stopFn = nil
	a.Svc.clipTracker.mu.Unlock()
	if off != nil {
		off()
	}
}

func (a *App) onClipboardLinksDetected(links []string) {
	if len(links) == 0 || a == nil || a.Svc == nil {
		return
	}
	if len(links) == 1 {
		target := links[0]
		display := target
		if u, err := url.Parse(target); err == nil && u.Path != "" {
			if base := filepath.Base(u.Path); base != "" && base != "/" && base != "." {
				display = base
			}
		}
		a.Svc.Toast.PushWithAction(
			a.Svc.TPeek("clipboard.detected.single"),
			feedback.TruncateRunes(display, 56),
			feedback.ToneAccent,
			a.Svc.TPeek("sniffer.modal.grab"),
			func() {
				conn := 8
				if a.NewConnSig != nil {
					conn = a.NewConnSig.Peek()
				}
				snap, err := a.Svc.Mgr.Submit(core.TaskSpec{URI: target, MaxConnections: conn})
				if err != nil {
					a.Svc.Toast.Push(a.Svc.TPeek("toast.submission_failed"), err.Error(), feedback.ToneDanger)
					return
				}
				a.Svc.SelectedTaskSig.Set(snap.Spec.ID)
				a.Svc.RefreshTasks()
				a.SwitchWorkspace(TabTransfers)
			},
		)
		return
	}

	joined := strings.Join(links, "\n")
	a.Svc.Toast.PushWithAction(
		a.Svc.TPeek("clipboard.detected.batch"),
		fmt.Sprintf(a.Svc.TPeek("clipboard.detected.count"), len(links)),
		feedback.ToneAccent,
		a.Svc.TPeek("topbar.add_task"),
		func() {
			a.NewURLSig.Set(joined)
			a.Svc.NewDialogOpen.Set(true)
		},
	)
}

// CopyTextToClipboard writes text to the OS clipboard without re-triggering the clipboard link watcher.
func (sv *Services) CopyTextToClipboard(text, toastTitle string) {
	if sv == nil || strings.TrimSpace(text) == "" {
		return
	}
	if sv.clipTracker == nil {
		sv.clipTracker = newClipboardTracker()
	}
	sv.clipTracker.markSelfCopy(text)
	desktop.Clipboard.WriteText(text)
	if toastTitle != "" && sv.Toast != nil {
		sv.Toast.Push(toastTitle, feedback.TruncateRunes(text, 60), feedback.ToneNeutral)
	}
}

// OpenTaskFile opens a completed download in the OS default handler asynchronously.
func (sv *Services) OpenTaskFile(t core.TaskStatusSnapshot) {
	if sv == nil || strings.TrimSpace(t.DestPath) == "" {
		return
	}
	p := t.DestPath
	if _, err := os.Stat(p); err != nil {
		if sv.Toast != nil {
			sv.Toast.Push(sv.TPeek("transfers.toast.file_missing"), p, feedback.ToneWarning)
		}
		return
	}
	go func() { _ = desktop.Shell.OpenPath(p) }()
}

// RevealTaskInFolder highlights the downloaded file in the OS file manager, falling back to its save folder.
func (sv *Services) RevealTaskInFolder(t core.TaskStatusSnapshot) {
	if sv == nil {
		return
	}
	p := strings.TrimSpace(t.DestPath)
	dir := strings.TrimSpace(t.Spec.SaveDir)
	if dir == "" && p != "" {
		dir = filepath.Dir(p)
	}
	go func() {
		if p != "" {
			if _, err := os.Stat(p); err == nil {
				desktop.Shell.ShowItemInFolder(p)
				return
			}
		}
		if dir != "" {
			_ = desktop.Shell.OpenPath(dir)
		}
	}()
}
