# Siphon User Guide

## Getting Started

Launch `siphon` to open the desktop application, or send links from any terminal or automation script:

- `siphon grab <url>` — Add a single file or media stream link to your download queue.
- `siphon mirror --depth 3 <site-url>` — Save a complete website for offline reading.
- `siphon torrent <magnet-or-file>` — Add or inspect a magnet link or `.torrent` bundle.
- `siphon status` / `siphon list` — Check live download speed and active tasks.

## Navigating the Interface

Use the vertical icon rail on the far left to switch between workspaces:

- **Tasks**: View active, paused, and completed downloads as visual cards, filter by category in the secondary sidebar, watch the live speed graph, and inspect the 64-cell segment map at the bottom.
- **Swarms**: Paste magnet links or `.torrent` paths to review included files, total size, and trackers before starting.
- **Mirror**: Enter a website address, choose link depth and parallel workers, and export an offline copy or single `.zip` archive.
- **Vault**: Store login rules (`Bearer`, `Basic`, `Cookie`, or custom headers) for private servers and review active sessions handed off from your browser.
- **Themes**: Switch between 10 built-in Dark and Light themes (or click the **Light / Dark** toggle in the top bar), pick your preferred corner style (`Soft`, `Compact`, or `Sharp`), toggle fluid shimmer effects, replay the launch animation, register browser integration, and set global bandwidth limits.

## Batch Downloads & Floating Quick Drop

- Click **+ Add Task** in the top bar (or the glowing **+** button at the bottom of the left rail) to paste multiple download links—one per line—along with custom save folders, connection counts, or an optional SHA-256 checksum.
- Click **Quick Drop** in the top bar to open a compact floating drop target for rapid one-click link capture.
