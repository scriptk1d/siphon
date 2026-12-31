# Siphon Engineering Architecture & Profiling Report

## 1. Single-Binary Four-Mode Runtime

`cmd/siphon` compiles with `CGO_ENABLED=0` and `GOEXPERIMENT=simd` into a single self-contained native executable operating in four modes:

1. **Workbench GUI Mode (`siphon`)**: Mounts `pkg/workbench` on `github.com/scriptk1d/nothing` (`v0.8.2`) with a dual-rail reactive layout, hardware-SDF vector animations (`Painter.FillGradient` / `Painter.AnimationFrame`), 10 Dark & Light OKLab themes, and race-free atomic dirty-flag UI synchronization (`Services.SyncOnUIThread`).
2. **Headless Daemon Mode (`siphon --daemon`)**: Runs the multi-protocol transfer kernel and local authenticated IPC server (`pkg/ipc`) with zero GUI allocations. On macOS/BSD where deep temporary paths exceed `sockaddr_un.sun_path` (`104` bytes), `ipc.NewServer` transparently binds a `0600` short socket under `/tmp/siphon-<hash>.sock` via pointer indirection.
3. **CLI Thin-Client Mode (`siphon grab|mirror|torrent|auth|status|list|pause|resume|cancel`)**: Submits authenticated JSON-RPC envelopes over `pkg/ipc` with sub-millisecond startup latency and `--standalone` inline execution fallback. On Windows (`-H=windowsgui`), `attachParentConsoleForCLI()` reattaches stdout/stderr cleanly to parent PowerShell/CMD consoles while preserving pipe redirections.
4. **Browser Native Host Mode (`siphon native-host`)**: Speaks 32-bit little-endian length-prefixed JSON stdio frames (`<= 4 MiB` safety cap in `pkg/bridge`) with `extensions/webext`, atomically handing off transient browser cookies, Referer, and request headers into `pkg/authvault`.

## 2. Flamegraph Profiling & Hot-Path Optimizations

Real `go tool pprof` CPU and `alloc_space` heap flamegraphs are stored in:

- [CPU Flamegraph (`docs/benchmarks/flamegraph-cpu.svg`)](benchmarks/flamegraph-cpu.svg)
- [Heap Allocation Flamegraph (`docs/benchmarks/flamegraph-alloc.svg`)](benchmarks/flamegraph-alloc.svg)

### Verified Benchmark Deltas (`CGO_ENABLED=0 GOEXPERIMENT=simd`, Linux `amd64`)

| Benchmark | Baseline (Before) | Optimized (After) | Improvement |
| :--- | :--- | :--- | :--- |
| `BenchmarkSegmentedWorkStealing8Streams` (4 MiB, 8 streams) | `350.90 MB/s` (`673,887 B/op`) | **`501.56 MB/s`** (`383,579 B/op`) | **`+42.9%` throughput / `-43.1%` heap** |
| `BenchmarkBencodeInspectTorrent` (Decode + InfoHash v1/v2) | `67.22 MB/s` (`4,504 B/op`, `103 allocs/op`) | **`106.92 MB/s`** (`2,880 B/op`, `69 allocs/op`) | **`+59.1%` throughput / `-36.1%` heap** |
| `BenchmarkRateLimiterUnlimitedFastPath` (Parallel `WaitN`) | `1.192 ns/op` (`0 B/op`, `0 allocs/op`) | **`0.698 ns/op`** (`0 B/op`, `0 allocs/op`) | **`+70.7%` ops/sec (1.0B+ ops/s)** |
| `BenchmarkSegmentPlannerBisectAndBuckets` (16x Bisect + 64-Cell) | `12 allocs/op` | **`7 allocs/op`** | **`-41.7%` allocations** |
| `BenchmarkWorkbench60FPSFrameRender` (`1280x800` UI Frame) | — | **`4,048 ns/op` (`0 B/op`, `0 allocs/op`)** | **`~4.0 us/frame` zero-alloc steady state** |

### Key Architectural Optimizations Guided by Flamegraphs

1. **Zero-Reencode Bencode InfoHash Slicing (`pkg/bittorrent/bencode.go`)**: Captures the exact `[infoStart:infoEnd]` byte slice during single-pass `.torrent` parsing and hashes `raw[infoStart:infoEnd]` directly, completely eliminating `EncodeBencode` + `bytes.growSlice` (`149.5 MiB` eliminated from `alloc_space`) while ensuring strict BEP-3 fidelity.
2. **Pooled `128 KiB` Segment Buffers & Transport Tuning (`pkg/engine/segmented/driver.go`)**: Replaces per-span heap buffer allocations with a `sync.Pool` of `128 KiB` aligned read slabs, sets `DisableCompression: true` on `http.Transport` to avoid transparent gzip overhead on binary ranges, and formats `Range` headers via stack-backed `strconv.AppendInt`.
3. **O(1) Indexed `SegmentPlanner.Advance` & Pre-Sized 32-Span Slabs (`pkg/core/bitmap.go`)**: Eliminates slice growth during work-stealing bisections and replaces linear span scans on every network read with direct slot indexing and zero-allocation `RenderBucketsInto`.
4. **Lock-Free Unlimited `RateLimiter.WaitN` (`pkg/core/limiter.go`)**: Short-circuits via a single `atomic.Int64.Load()` whenever bandwidth throttling is disabled (`limitBPS <= 0`).

## 3. Industrial Robustness & Chaos Hardening

- **Crash-Safe Atomic Persistence (`pkg/core/safeio.go`)**: `tasks.json`, `.siphon.meta` range checkpoints, and `auth_vault.json` are written to sibling `.tmp.<rand>` files, flushed via `File.Sync()`, and atomically renamed into place.
- **Transient Fault Self-Healing**: Per-segment exponential backoff retries automatically recover mid-stream TCP resets, unexpected EOFs, and HTTP `429`/`500`/`502`/`503`/`504` responses from the exact persisted byte offset, while `If-Range` (`ETag`) validation fails closed if the remote file mutates mid-download.
- **Path Traversal & OS Device Sanitization**: `SanitizeFileName` and `SafeJoinUnder` block `..` traversal, absolute roots, NUL/control characters, CRLF header injection, deeply nested Bencode bombs (`> 64` levels), and reserved Windows device names (`CON`, `PRN`, `AUX`, `NUL`, `COM1..9`, `LPT1..9`) across HTTP `Content-Disposition`, `.torrent` multi-file trees, and mirrored web paths.

## 4. Build & Verification Commands

```bash
CGO_ENABLED=0 GOEXPERIMENT=simd go vet ./...
CGO_ENABLED=0 GOEXPERIMENT=simd go test -count=1 ./...
CGO_ENABLED=0 GOEXPERIMENT=simd go test -run='^$' -bench=. -benchmem ./pkg/core ./pkg/workbench
CGO_ENABLED=0 GOEXPERIMENT=simd go build -trimpath -ldflags="-s -w" ./cmd/siphon
```
