# Siphon Engineering Architecture

## Single-Binary Four-Mode Runtime

`cmd/siphon` compiles with `CGO_ENABLED=0` into a single self-contained binary operating in four modes:

1. **Workbench GUI Mode (`siphon`)**: Mounts `pkg/workbench` on top of `github.com/scriptk1d/nothing` (`v0.8.2`) with `0px` sharp flat industrial geometry, hosting the embedded transfer kernel and local IPC bus (or attaching to an existing daemon).
2. **Headless Daemon Mode (`siphon --daemon`)**: Runs the multi-protocol transfer kernel and local Unix Domain Socket / Windows Named Pipe RPC bus with zero GUI context.
3. **CLI Thin-Client Mode (`siphon grab|mirror|torrent|auth|status`)**: Submits authenticated RPC envelopes over `pkg/ipc` in sub-millisecond latency, with `--standalone` inline execution fallback.
4. **Browser Native Host Mode (`siphon native-host`)**: Speaks 32-bit little-endian length-prefixed JSON stdio frames (`pkg/bridge`) with the Manifest V3 WebExtension (`extensions/webext`), atomically handing off transient Cookies, Referer, and dynamic request headers into `pkg/authvault`.

## Build & Verification

```bash
CGO_ENABLED=0 go vet ./...
CGO_ENABLED=0 go test -race ./...
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" ./cmd/siphon
```
