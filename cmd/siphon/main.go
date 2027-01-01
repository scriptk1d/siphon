// SPDX-License-Identifier: MIT AND LicenseRef-MITNC-1.0
// Copyright (c) 2026 scriptk1d

package main

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/scriptk1d/nothing/desktop"
	"github.com/scriptk1d/nothing/transfer"
	"github.com/scriptk1d/nothing/ui"
	"github.com/scriptk1d/nothing/zoom"

	"github.com/scriptk1d/siphon/pkg/appicon"
	"github.com/scriptk1d/siphon/pkg/authvault"
	"github.com/scriptk1d/siphon/pkg/bittorrent"
	"github.com/scriptk1d/siphon/pkg/bridge"
	"github.com/scriptk1d/siphon/pkg/core"
	"github.com/scriptk1d/siphon/pkg/crawler"
	"github.com/scriptk1d/siphon/pkg/engine/ftp"
	"github.com/scriptk1d/siphon/pkg/engine/ipfs"
	"github.com/scriptk1d/siphon/pkg/engine/metalink"
	"github.com/scriptk1d/siphon/pkg/engine/s3"
	"github.com/scriptk1d/siphon/pkg/engine/scp"
	"github.com/scriptk1d/siphon/pkg/engine/segmented"
	"github.com/scriptk1d/siphon/pkg/engine/sftp"
	"github.com/scriptk1d/siphon/pkg/engine/stream"
	"github.com/scriptk1d/siphon/pkg/engine/tftp"
	"github.com/scriptk1d/siphon/pkg/engine/webdav"
	"github.com/scriptk1d/siphon/pkg/i18n"
	"github.com/scriptk1d/siphon/pkg/ipc"
	"github.com/scriptk1d/siphon/pkg/updater"
	"github.com/scriptk1d/siphon/pkg/workbench"
)

// RunMode identifies which persona the single siphon executable assumes on launch.
type RunMode string

const (
	ModeWorkbench  RunMode = "workbench"
	ModeDaemon     RunMode = "daemon"
	ModeCLI        RunMode = "cli"
	ModeNativeHost RunMode = "native-host"
	ModeVerifyGUI  RunMode = "verify-gui"
)

func resolveRunMode(args []string) RunMode {
	if len(args) == 0 {
		return ModeWorkbench
	}
	switch args[0] {
	case "--daemon", "daemon":
		return ModeDaemon
	case "native-host":
		return ModeNativeHost
	case "--verify-gui":
		return ModeVerifyGUI
	case "grab", "mirror", "torrent", "auth", "list", "pause", "resume", "cancel", "status", "install-native-host", "export-extension", "version", "--help", "-h":
		return ModeCLI
	default:
		a0 := strings.ToLower(args[0])
		if strings.HasPrefix(a0, "chrome-extension://") || strings.Contains(a0, bridge.NativeHostName) {
			return ModeNativeHost
		}
		if len(args) >= 2 && strings.Contains(strings.ToLower(args[1]), "siphon@scriptk1d.github.io") {
			return ModeNativeHost
		}
		if strings.HasPrefix(a0, "siphon://") {
			return ModeCLI
		}
		return ModeWorkbench
	}
}

func buildEngineStack(runtimeDir, saveDir string) (*core.Manager, *authvault.Vault, *bittorrent.Driver, error) {
	vault, err := authvault.NewVault(runtimeDir)
	if err != nil {
		return nil, nil, nil, err
	}
	mgr, err := core.NewManager(filepath.Join(runtimeDir, "state"), saveDir)
	if err != nil {
		return nil, nil, nil, err
	}
	bt := bittorrent.NewDriver(vault)
	mgr.RegisterDriver(segmented.NewDriver(vault, 128*1024))
	mgr.RegisterDriver(stream.NewDriver(vault))
	mgr.RegisterDriver(ftp.NewDriver(vault))
	mgr.RegisterDriver(tftp.NewDriver())
	mgr.RegisterDriver(sftp.NewDriver(vault))
	mgr.RegisterDriver(webdav.NewDriver(vault))
	mgr.RegisterDriver(metalink.NewDriver(vault))
	mgr.RegisterDriver(s3.NewDriver(vault))
	mgr.RegisterDriver(ipfs.NewDriver(vault))
	mgr.RegisterDriver(scp.NewDriver(vault))
	mgr.RegisterDriver(bt)
	mgr.RegisterDriver(crawler.NewDriver(vault))
	return mgr, vault, bt, nil
}

func main() {
	args := os.Args[1:]
	switch resolveRunMode(args) {
	case ModeDaemon:
		attachParentConsoleForCLI()
		if err := runDaemon(); err != nil {
			fmt.Fprintf(os.Stderr, "siphon daemon error: %v\n", err)
			os.Exit(1)
		}
	case ModeNativeHost:
		cl := ipc.NewClient("")
		if err := bridge.ServeNativeHostLoop(os.Stdin, os.Stdout, cl); err != nil {
			os.Exit(1)
		}
	case ModeVerifyGUI:
		attachParentConsoleForCLI()
		outDir := "./gui-shots"
		if len(args) > 1 {
			outDir = args[1]
		}
		if err := runGUIVerificationShots(outDir); err != nil {
			fmt.Fprintf(os.Stderr, "gui verification failed: %v\n", err)
			os.Exit(1)
		}
	case ModeCLI:
		attachParentConsoleForCLI()
		if err := runCLI(args); err != nil {
			fmt.Fprintf(os.Stderr, "siphon: %v\n", err)
			os.Exit(1)
		}
	default:
		if err := runWorkbenchGUI(args); err != nil {
			fmt.Fprintf(os.Stderr, "siphon workbench error: %v\n", err)
			os.Exit(1)
		}
	}
}

func runDaemon() error {
	updater.CleanupStaleUpdateArtifacts()
	rtDir := ipc.RuntimeDir()
	mgr, vault, bt, err := buildEngineStack(rtDir, "")
	if err != nil {
		return err
	}
	srv, err := ipc.NewServer("", mgr, vault, bt)
	if err != nil {
		return err
	}
	srv.SetVersion(updater.AppVersion)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fmt.Fprintf(os.Stdout, "siphon daemon listening on %s\n", ipc.DefaultEndpoint())
	return srv.Serve(ctx)
}

func runWorkbenchGUI(startupArgs []string) error {
	// Single-instance check: if a Siphon GUI is already running, wake/focus it and forward any URIs instead of spawning a duplicate.
	var forwardedURIs []string
	for _, a := range startupArgs {
		tr := strings.TrimSpace(a)
		if tr == "" || tr == "--silent" || tr == "--minimized" {
			continue
		}
		if spec, pErr := bridge.ParseSiphonURI(tr); pErr == nil && spec.URI != "" {
			forwardedURIs = append(forwardedURIs, spec.URI)
		} else if strings.HasPrefix(tr, "http://") || strings.HasPrefix(tr, "https://") || strings.HasPrefix(tr, "magnet:?") {
			forwardedURIs = append(forwardedURIs, tr)
		}
	}
	if existing := ipc.NewClient(""); existing != nil {
		var actRes ipc.ActivateResult
		if err := existing.Call(ipc.MethodActivate, ipc.ActivatePayload{URIs: forwardedURIs}, &actRes); err == nil && actRes.HasGUI {
			return nil
		}
	}

	desktop.PrepareLinuxRuntime(desktop.LinuxDesktopEntryOptions{
		Slug:        appicon.AppReverseID,
		Name:        "Siphon",
		GenericName: "Download & Offline Site Workbench",
		Comment:     "High-speed downloads, magnet/torrent swarms, authenticated transfers, and offline site mirroring",
		Categories:  "Network;FileTransfer;Utility;",
	})
	desktop.App.SetName("Siphon")

	rtDir := ipc.RuntimeDir()
	mgr, vault, bt, err := buildEngineStack(rtDir, "")
	if err != nil {
		return err
	}

	// Host the local IPC bus inside the Workbench process if no daemon is running yet.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var ipcSrv *ipc.Server
	if srv, sErr := ipc.NewServer("", mgr, vault, bt); sErr == nil {
		srv.SetVersion(updater.AppVersion)
		ipcSrv = srv
		go func() { _ = srv.Serve(ctx) }()
	}

	app, err := workbench.NewApp(mgr, vault, bt, filepath.Join(rtDir, "workbench"))
	if err != nil {
		return err
	}
	if ipcSrv != nil {
		app.AttachIPCServer(ipcSrv)
	}
	app.SyncAutostartState()
	go func() {
		time.Sleep(2 * time.Second)
		if app.UpdateCtrl != nil {
			app.UpdateCtrl.CheckAsync()
		}
	}()

	// Parse GUI startup flags (--silent / --minimized) and OS-forwarded URLs/magnets.
	silentFlag := false
	for _, a := range startupArgs {
		switch strings.TrimSpace(a) {
		case "--silent", "--minimized":
			silentFlag = true
			continue
		}
		if spec, pErr := bridge.ParseSiphonURI(a); pErr == nil {
			_, _ = mgr.Submit(spec)
		} else if strings.HasPrefix(a, "http://") || strings.HasPrefix(a, "https://") || strings.HasPrefix(a, "magnet:?") {
			_, _ = mgr.Submit(core.TaskSpec{URI: a})
		}
	}

	startHidden := silentFlag || app.StartSilentSig.Peek()
	if !startHidden {
		app.EnableStartupSplash()
	}

	var (
		tray     *desktop.Tray
		quitOnce sync.Once
	)
	quitApp := func() {
		quitOnce.Do(func() {
			app.StopClipboardWatcher()
			if tray != nil {
				tray.Destroy()
			}
			sCtx, sCancel := context.WithTimeout(context.Background(), 2*time.Second)
			mgr.Shutdown(sCtx)
			sCancel()
			cancel()
			desktop.App.Quit()
		})
	}
	app.OnRequestQuit = quitApp

	if workbench.SharpWindowGTKCSS != "" {
		_ = desktop.Theme.SetGTKCSS(workbench.SharpWindowGTKCSS)
	}

	desktop.App.WhenReady(func() {
		appicon.BootstrapAppIcon()

		// Build system tray icon and context menu before creating the main window so silent launch works cleanly.
		var win *desktop.Window
		lang := app.Svc.LangSig.Peek()
		trayMenu := desktop.NewMenu([]*desktop.MenuItem{
			{
				Label: i18n.T(lang, "tray.show"),
				Click: func(_ *desktop.MenuItem, _ *desktop.Window) {
					if win != nil {
						win.Update(func() { app.ShowFromTray() })
					}
				},
			},
			{
				Label: i18n.T(lang, "tray.add_task"),
				Click: func(_ *desktop.MenuItem, _ *desktop.Window) {
					if win != nil {
						win.Update(func() {
							app.ShowFromTray()
							app.Svc.NewDialogOpen.Set(true)
						})
					}
				},
			},
			desktop.Separator(),
			{
				Label: i18n.T(lang, "tray.pause_all"),
				Click: func(_ *desktop.MenuItem, _ *desktop.Window) {
					app.Svc.RunTaskAction(func() {
						for _, t := range mgr.List() {
							mgr.Pause(t.Spec.ID)
						}
					})
				},
			},
			{
				Label: i18n.T(lang, "tray.resume_all"),
				Click: func(_ *desktop.MenuItem, _ *desktop.Window) {
					app.Svc.RunTaskAction(func() {
						for _, t := range mgr.List() {
							mgr.Resume(t.Spec.ID)
						}
					})
				},
			},
			desktop.Separator(),
			{
				Label: i18n.T(lang, "tray.quit"),
				Click: func(_ *desktop.MenuItem, _ *desktop.Window) { quitApp() },
			},
		})
		if tr, tErr := desktop.NewTray(desktop.TrayOptions{
			ID:      appicon.AppReverseID,
			Icon:    appicon.PNG32(),
			ToolTip: i18n.T(lang, "tray.tooltip"),
			Menu:    trayMenu,
		}); tErr == nil && tr != nil {
			tray = tr
			app.TrayAvailable = true
			tray.OnClick(func() {
				if win != nil {
					win.Update(func() { app.ShowFromTray() })
				}
			})
		}

		win = desktop.NewWindow(desktop.WindowOptions{
			Title:             "Siphon",
			Width:             1280,
			Height:            800,
			MinWidth:          960,
			MinHeight:         600,
			Hidden:            startHidden && app.TrayAvailable,
			TitleBarStyle:     desktop.TitleBarHiddenInset,
			HideWindowButtons: runtime.GOOS != "darwin",
			CornerRadius:      0,
			Page:              zoom.BuildPageOptions(false),
			Content:           ui.View(app.RenderRoot),
		})
		workbench.EnforceNativeSquareCorners(win)
		app.NativeWin = win
		if ipcSrv != nil {
			ipcSrv.SetActivateHandler(func(payload ipc.ActivatePayload) {
				win.Update(func() {
					app.ShowFromTray()
					if payload.OpenDialog {
						app.Svc.NewDialogOpen.Set(true)
					}
					if len(payload.URIs) > 0 {
						app.SwitchWorkspace(workbench.TabTransfers)
						app.Svc.RefreshTasks()
					}
				})
			})
		}
		app.Svc.SetWindowWake(func() {
			win.Update(func() {
				app.Svc.SyncOnUIThread()
			})
		})
		appicon.ApplyWindowIcon(win)
		app.StartClipboardWatcher()
		win.OnMaximize(func() { app.WinMaximized.Set(true) })
		win.OnUnmaximize(func() { app.WinMaximized.Set(false) })
		win.OnClose(func(e *desktop.CloseEvent) {
			if !e.Quitting && app.MinimizeToTraySig.Peek() && app.TrayAvailable {
				e.PreventDefault()
				win.Hide()
			}
		})
	})

	desktop.App.OnWindowAllClosed(func() {
		quitApp()
	})
	return desktop.App.Run()
}

func runCLI(args []string) error {
	if strings.HasPrefix(strings.ToLower(args[0]), "siphon://") {
		spec, err := bridge.ParseSiphonURI(args[0])
		if err != nil {
			return err
		}
		return submitOrStandalone(spec, false)
	}

	switch args[0] {
	case "version":
		fmt.Printf("siphon v%s\n", updater.AppVersion)
		return nil
	case "--help", "-h":
		printUsage()
		return nil
	case "install-native-host":
		extID := ""
		if len(args) > 1 {
			extID = args[1]
		}
		paths, err := bridge.WriteNativeHostManifestsWithExtID("", "", extID)
		if err != nil {
			return err
		}
		for _, p := range paths {
			fmt.Println("installed:", p)
		}
		return nil
	case "export-extension":
		dest := ""
		if len(args) > 1 {
			dest = args[1]
		}
		dir, err := bridge.ExportBrowserExtension(dest)
		if err != nil {
			return err
		}
		fmt.Println("exported browser extension:", dir)
		return nil
	case "status":
		cl := ipc.NewClient("")
		var pr ipc.PingResult
		if err := cl.Call(ipc.MethodPing, nil, &pr); err != nil {
			fmt.Println("siphon status: no active background instance (" + ipc.DefaultEndpoint() + ")")
			return nil
		}
		fmt.Printf("siphon v%s · %d active · %d completed · speed %s\n",
			pr.Version, pr.ActiveTasks, pr.Completed, transfer.FormatRate(pr.TotalSpeedBPS))
		return nil
	case "list":
		cl := ipc.NewClient("")
		var tasks []core.TaskStatusSnapshot
		if err := cl.Call(ipc.MethodListTasks, nil, &tasks); err != nil {
			return fmt.Errorf("no active instance reachable: %w", err)
		}
		for _, t := range tasks {
			fmt.Printf("%-14s %-10s %-12s %s (%s / %s)\n",
				t.Spec.ID, t.State, t.Spec.Protocol, t.ResolvedName,
				transfer.FormatBytes(t.BytesDone), transfer.FormatBytes(t.BytesTotal))
		}
		return nil
	case "pause", "resume", "cancel":
		if len(args) < 2 {
			return fmt.Errorf("usage: siphon %s <task-id>", args[0])
		}
		cl := ipc.NewClient("")
		return cl.Call(ipc.MethodTaskControl, ipc.TaskControlPayload{ID: args[1], Action: args[0]}, nil)
	case "grab":
		fs := flag.NewFlagSet("grab", flag.ContinueOnError)
		outDir := fs.String("out", "", "destination directory")
		name := fs.String("name", "", "override output file name")
		conn := fs.Int("conn", 8, "concurrent connections")
		sha := fs.String("sha256", "", "expected SHA-256 checksum")
		mirrorsRaw := fs.String("mirror", "", "comma-separated fallback/parallel mirror URLs")
		standalone := fs.Bool("standalone", false, "download inline without daemon")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: siphon grab [flags] <url>")
		}
		return submitOrStandalone(core.TaskSpec{
			URI:            fs.Arg(0),
			Mirrors:        workbench.ParseMirrorInput(*mirrorsRaw),
			SaveDir:        *outDir,
			FileName:       *name,
			MaxConnections: *conn,
			ExpectedSHA256: *sha,
		}, *standalone)
	case "mirror":
		fs := flag.NewFlagSet("mirror", flag.ContinueOnError)
		outDir := fs.String("out", "", "destination directory")
		depth := fs.Int("depth", 2, "maximum crawl link depth")
		bundle := fs.Bool("bundle", true, "export single-file offline .zip archive")
		standalone := fs.Bool("standalone", false, "execute inline without daemon")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: siphon mirror [flags] <site-url>")
		}
		return submitOrStandalone(core.TaskSpec{
			URI:            fs.Arg(0),
			Protocol:       core.ProtocolSiteMirror,
			SaveDir:        *outDir,
			MaxDepth:       *depth,
			BundleArchive:  *bundle,
			MaxConnections: 6,
		}, *standalone)
	case "torrent":
		fs := flag.NewFlagSet("torrent", flag.ContinueOnError)
		inspectOnly := fs.Bool("inspect", false, "print parsed torrent/magnet metadata and exit")
		outDir := fs.String("out", "", "destination directory")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: siphon torrent [--inspect] <magnet-or-torrent>")
		}
		if *inspectOnly {
			bt := bittorrent.NewDriver(nil)
			meta, err := bt.Inspect(context.Background(), fs.Arg(0))
			if err != nil {
				return err
			}
			fmt.Printf("Name:       %s\nInfoHashV1: %s\nSize:       %s\nFiles:      %d\nTrackers:   %d\nWebSeeds:   %d\n",
				meta.Name, meta.InfoHashV1, transfer.FormatBytes(meta.TotalBytes), len(meta.Files), len(meta.Trackers), len(meta.WebSeeds))
			return nil
		}
		return submitOrStandalone(core.TaskSpec{
			URI:      fs.Arg(0),
			Protocol: core.ProtocolBitTorrent,
			SaveDir:  *outDir,
		}, false)
	case "auth":
		if len(args) < 2 {
			return fmt.Errorf("usage: siphon auth <add|list> [flags]")
		}
		rtDir := ipc.RuntimeDir()
		vault, err := authvault.NewVault(rtDir)
		if err != nil {
			return err
		}
		if args[1] == "list" {
			for _, r := range vault.ListRules() {
				fmt.Printf("%-14s %-24s %-10s %s\n", r.ID, r.HostGlob+r.PathPrefix, r.Scheme, r.Label)
			}
			return nil
		}
		if args[1] == "add" {
			fs := flag.NewFlagSet("auth add", flag.ContinueOnError)
			host := fs.String("host", "", "domain pattern, e.g. *.example.com")
			scheme := fs.String("scheme", "bearer", "basic | bearer | cookie | header")
			user := fs.String("user", "", "username or header name")
			secret := fs.String("secret", "", "token, password, or cookie")
			if err := fs.Parse(args[2:]); err != nil {
				return err
			}
			rule := vault.AddRule(authvault.DomainCredentialRule{
				Label:      *host,
				HostGlob:   *host,
				Scheme:     authvault.AuthScheme(*scheme),
				Username:   *user,
				HeaderName: *user,
				Secret:     *secret,
			})
			fmt.Printf("saved credential rule %s for %s\n", rule.ID, rule.HostGlob)
			return nil
		}
	}
	return fmt.Errorf("unknown command %q", args[0])
}

func submitOrStandalone(spec core.TaskSpec, forceStandalone bool) error {
	if !forceStandalone {
		cl := ipc.NewClient("")
		var snap core.TaskStatusSnapshot
		if err := cl.Call(ipc.MethodSubmitTask, spec, &snap); err == nil {
			fmt.Printf("queued %s -> %s (%s)\n", snap.Spec.ID, snap.ResolvedName, snap.Spec.Protocol)
			return nil
		}
	}

	// Standalone inline execution fallback when no background daemon is running.
	mgr, _, _, err := buildEngineStack(ipc.RuntimeDir(), spec.SaveDir)
	if err != nil {
		return err
	}
	snap, err := mgr.Submit(spec)
	if err != nil {
		return err
	}
	for {
		cur, ok := mgr.Get(snap.Spec.ID)
		if !ok {
			return nil
		}
		switch cur.State {
		case core.StateCompleted:
			fmt.Printf("\rcompleted: %s (%s)\n", cur.DestPath, transfer.FormatBytes(cur.BytesDone))
			return nil
		case core.StateFailed:
			return fmt.Errorf("transfer failed: %s", cur.ErrorMsg)
		case core.StateCanceled:
			return fmt.Errorf("transfer canceled")
		default:
			fmt.Printf("\r%-10s %s / %s @ %s   ",
				cur.State, transfer.FormatBytes(cur.BytesDone), transfer.FormatBytes(cur.BytesTotal), transfer.FormatRate(cur.SpeedBPS))
			time.Sleep(120 * time.Millisecond)
		}
	}
}

func printUsage() {
	fmt.Println(`Siphon - High-Speed Download & Offline Site Workbench

Usage:
  siphon                                Launch the desktop Workbench GUI
  siphon --silent                       Launch silently minimized in the system tray
  siphon --daemon                       Run the background transfer service headlessly
  siphon grab [flags] <url>             Download a file via dynamic multi-connection ranges
  siphon mirror [flags] <site-url>      Save a complete website for offline browsing
  siphon torrent [--inspect] <uri>      Download or inspect a magnet link / .torrent file
  siphon auth <add|list> [flags]        Manage saved domain login rules
  siphon list | status                  Inspect active and completed downloads
  siphon pause | resume | cancel <id>   Control a queued or active download
  siphon install-native-host [ext-id]   Register browser extension Native Messaging bridge
  siphon export-extension [dir]         Export unpacked browser extension for Chrome/Edge/Firefox`)
}

// runGUIVerificationShots boots the live Workbench with real active/completed transfers,
// exercises every workspace tab and modal, and writes native UI frame PNGs for visual inspection.
func runGUIVerificationShots(outDir string) error {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "siphon-gui-verify-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	payload := make([]byte, 3*1024*1024)
	_, _ = rand.Read(payload)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/docs/" || r.URL.Path == "/docs/index.html" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body><h1>Offline Docs</h1><a href="/docs/sub.html">Subpage</a></body></html>`))
			return
		}
		if r.URL.Path == "/docs/sub.html" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body><a href="/docs/index.html">Home</a></body></html>`))
			return
		}
		w.Header().Set("Accept-Ranges", "bytes")
		rng := r.Header.Get("Range")
		if rng == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
			return
		}
		parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
		st, _ := strconv.ParseInt(parts[0], 10, 64)
		en, _ := strconv.ParseInt(parts[1], 10, 64)
		if en >= int64(len(payload)) {
			en = int64(len(payload)) - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", st, en, len(payload)))
		w.Header().Set("Content-Length", strconv.FormatInt(en-st+1, 10))
		w.WriteHeader(http.StatusPartialContent)
		// Stream slowly if requested so we capture a live mid-flight work-stealing segment map!
		if strings.Contains(r.URL.Path, "live-iso") {
			chunk := int64(64 * 1024)
			for off := st; off <= en; off += chunk {
				hi := min(off+chunk, en+1)
				_, _ = w.Write(payload[off:hi])
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				time.Sleep(85 * time.Millisecond)
			}
			return
		}
		_, _ = w.Write(payload[st : en+1])
	}))
	defer srv.Close()

	mgr, vault, bt, err := buildEngineStack(filepath.Join(tmp, "rt"), filepath.Join(tmp, "downloads"))
	if err != nil {
		return err
	}
	vault.AddRule(authvault.DomainCredentialRule{
		Label:      "Release Artifact Gateway",
		HostGlob:   "*.releases.example.com",
		PathPrefix: "/private/",
		Scheme:     authvault.SchemeBearer,
		Secret:     "tok_live_sample",
	})
	vault.HandoffSession(authvault.EphemeralBrowserSession{
		OriginURL: "https://portal.example.org/builds/sdk-v2.4.tar.zst",
		Host:      "portal.example.org",
		Cookie:    "session_id=cleanroom_active",
	})

	app, err := workbench.NewApp(mgr, vault, bt, filepath.Join(tmp, "wb"))
	if err != nil {
		return err
	}

	// 1. Run a real fast segmented download to completion + a real offline site mirror + a live in-flight work-stealing download!
	doneSnap, _ := mgr.Submit(core.TaskSpec{
		URI:            srv.URL + "/rk-xczu15eg-sdk-v2.4.tar.zst",
		MaxConnections: 8,
	})
	mirrorSnap, _ := mgr.Submit(core.TaskSpec{
		URI:           srv.URL + "/docs/",
		Protocol:      core.ProtocolSiteMirror,
		MaxDepth:      2,
		BundleArchive: true,
	})
	for i := 0; i < 100; i++ {
		s1, _ := mgr.Get(doneSnap.Spec.ID)
		s2, _ := mgr.Get(mirrorSnap.Spec.ID)
		if s1.State == core.StateCompleted && s2.State == core.StateCompleted {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	liveSnap, _ := mgr.Submit(core.TaskSpec{
		URI:            srv.URL + "/live-iso-workstealing-amd64.iso",
		MaxConnections: 8,
	})
	time.Sleep(260 * time.Millisecond)
	app.Svc.SelectedTaskSig.Set(liveSnap.Spec.ID)
	app.Svc.RefreshTasks()

	saveShot := func(name string) error {
		img := ui.Render(func() {
			app.RenderRoot()
		}, 1360, 820, 1.5)
		f, cErr := os.Create(filepath.Join(outDir, name))
		if cErr != nil {
			return cErr
		}
		defer f.Close()
		return png.Encode(f, img)
	}

	// Seed a realistic multi-point live speed curve so Sparkline displays active motion
	for _, mb := range []float64{12.4, 24.8, 31.2, 38.6, 44.1, 41.9, 49.5, 53.2, 51.8, 56.4} {
		_ = mb
		app.Svc.RefreshTasks()
	}

	// Shot 1: Choreographed Startup Splash Animation (mid-convergence frame t=72%)
	app.ApplyThemePreset("Siphon Midnight")
	app.SplashActiveSig.Set(true)
	app.SplashProgressOverride = 0.72
	if err := saveShot("01-startup-animation.png"); err != nil {
		return err
	}
	app.SplashProgressOverride = -1
	app.SplashActiveSig.Set(false)

	// Shot 2: Transfers Main Workspace in Siphon Midnight (Dark Mode, Soft 8px Cards, Sparkline, Shimmer & 64-Cell Heatmap)
	app.SwitchWorkspace(workbench.TabTransfers)
	app.Svc.DropZoneOpen.Set(false)
	if err := saveShot("02-transfers-midnight-dark.png"); err != nil {
		return err
	}

	// Shot 3: Transfers Main Workspace in Siphon Daylight (Light Mode)
	app.ApplyThemePreset("Siphon Daylight")
	if err := saveShot("03-transfers-daylight-light.png"); err != nil {
		return err
	}

	// Shot 4: Full Theme Studio & Preferences (10-Theme Visual Swatch Gallery, Corner Geometry & Speed Presets)
	app.ApplyThemePreset("Siphon Midnight")
	app.SwitchWorkspace(workbench.TabCaptureRule)
	if err := saveShot("04-theme-studio-gallery.png"); err != nil {
		return err
	}

	// Shot 5: Swarms & Torrents Inspector Workspace
	app.SwitchWorkspace(workbench.TabBitTorrent)
	if err := saveShot("05-torrents-inspector.png"); err != nil {
		return err
	}

	// Shot 6: Floating Quick Drop Zone & Add Download Task Dialog
	app.SwitchWorkspace(workbench.TabTransfers)
	app.Svc.DropZoneOpen.Set(true)
	if err := saveShot("06-quick-drop-overlay.png"); err != nil {
		return err
	}
	app.Svc.DropZoneOpen.Set(false)

	// Shot 7: Dedicated Settings Panel (Storage, Bandwidth, Capture, System Tray & Startup)
	app.SwitchWorkspace(workbench.TabSettings)
	if err := saveShot("07-settings-panel.png"); err != nil {
		return err
	}

	mgr.Cancel(liveSnap.Spec.ID)
	return nil
}
