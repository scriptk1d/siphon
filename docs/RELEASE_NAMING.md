# Cross-Platform Release Artifact Naming Specification

This specification defines a uniform, self-describing filename convention for cross-platform release artifacts. It ensures release assets group naturally by operating system and architecture when sorted alphabetically, remain unambiguous for users, and parse deterministically in automated updaters and package managers.

## 1. Canonical Template

```text
<app>-v<version>-<os>-<arch>[-<variant>].<ext>
```

Every published installer, archive, package, and build script (except checksum manifests) MUST follow this template.

## 2. Field Definitions

| Field | Required | Allowed Format / Values | Rules |
| :--- | :--- | :--- | :--- |
| `<app>` | Yes | Lowercase ASCII letters and digits (`siphon`) | Must match the canonical binary/slug name; no uppercase letters or underscores |
| `v<version>` | Yes | `vX.Y.Z` or `vX.Y.Z-prerelease.N` | SemVer 2.0 with mandatory lowercase `v` prefix matching the Git release tag |
| `<os>` | Yes | `linux`, `macos`, `windows` | Always explicit and user-facing; never mix `darwin`/`osx`/`win`, and never omit `<os>` on `.deb`, `.rpm`, `.dmg`, or installer executables |
| `<arch>` | Yes | `amd64`, `arm64`, `universal`, `386`, `riscv64`, `loong64` | Always normalized to canonical architecture tokens; never mix `x86_64`, `x64`, `aarch64`, or `i686` |
| `<variant>` | Conditional | `setup`, `portable`, `cli`, `PKGBUILD` | Required when multiple delivery forms exist for the same `<os>` + `<arch>` pair (for example installer vs. portable archive) |
| `<ext>` | Yes | Lowercase extension | Standard format extension (including compound extensions such as `.tar.gz`, `.tar.zst`, `.app.zip`) |

### Separator Rules

- Use hyphens (`-`) exclusively between top-level fields.
- Do not use underscores (`_`) in release filenames (re-name default packaging outputs such as `siphon_0.1.0_amd64.deb` or `siphon-0.1.0-1.x86_64.rpm` during the CI staging step).
- Use dots (`.`) only inside `<version>` and file extensions.

## 3. Standard Platform Matrix

| Platform | Delivery Type | Standard Filename Pattern |
| :--- | :--- | :--- |
| **Linux** | Debian / Ubuntu package | `siphon-v<version>-linux-<arch>.deb` |
| **Linux** | Fedora / RHEL package | `siphon-v<version>-linux-<arch>.rpm` |
| **Linux** | Portable compressed tarball | `siphon-v<version>-linux-<arch>.tar.gz` |
| **Linux** | Arch Linux build script | `siphon-v<version>-linux-<arch>-PKGBUILD` |
| **macOS** | Disk image installer | `siphon-v<version>-macos-<arch>.dmg` |
| **macOS** | Zipped application bundle | `siphon-v<version>-macos-<arch>.app.zip` |
| **macOS** | Standalone archive | `siphon-v<version>-macos-<arch>.tar.gz` |
| **Windows** | Graphical installer | `siphon-v<version>-windows-<arch>-setup.exe` |
| **Windows** | Portable ZIP archive | `siphon-v<version>-windows-<arch>-portable.zip` |
| **All** | Checksum manifest | `SHA256SUMS.txt` |

Supported `<arch>` values per platform:
- **Linux**: `amd64`, `arm64`, `386`, `riscv64`, `loong64`
- **macOS**: `arm64`, `amd64`, `universal`
- **Windows**: `amd64`, `arm64`, `386`

## 4. Archive Layout & Checksums

- **Portable archives** (`.tar.gz`, `.tar.zst`, `-portable.zip`) MUST unpack into a single top-level directory named `siphon-v<version>-<os>-<arch>/` containing the executable, `LICENSE`, and `README.md`.
- **macOS `.app.zip` bundles** MUST preserve resource forks and bundle hierarchy with `Siphon.app/` at the archive root.
- **`SHA256SUMS.txt`** MUST be generated from the final renamed release staging directory using standard two-space format (`<64-char-lowercase-hex>  <filename>`) with no directory prefixes.

## 5. Updater Parsing & CI Validation Contract

1. **Strict Architecture Filtering**: Updaters MUST recognize every published `<arch>` token (including `386`, `riscv64`, and `loong64`) and reject mismatched architectures rather than treating unrecognized tokens as architecture-neutral. Only `universal` may match both `amd64` and `arm64` on the same OS.
2. **Clean Re-Publication**: When renaming conventions change for an existing tag, remove stale assets from the release before uploading new artifacts so old and new naming schemes never coexist.
3. **CI Filename Gate**: Release pipelines SHOULD validate every staged filename (excluding `SHA256SUMS.txt`) against the canonical regex before publishing:

```regex
^[a-z0-9]+-v[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9._-]+)?-(linux|macos|windows)-(amd64|arm64|universal|386|riscv64|loong64)(-(setup|portable|cli|PKGBUILD))?(\.(deb|rpm|dmg|exe|zip|app\.zip|tar\.gz|tar\.zst))?$
```
