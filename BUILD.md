# FujiHDR development

## Build from source

Install Git, [Bun](https://bun.sh/) and [Go](https://go.dev/dl/). CI uses Bun 1.5.0 and the Go version in [go.mod](go.mod). The native worker also needs the following tools.

| System | Native build tools |
| --- | --- |
| Windows x64 | Zig 0.15.2 on PATH or set `ZIG_EXE`. The build downloads CMake and Ninja. |
| Ubuntu 24.04 | `sudo apt install build-essential cmake ninja-build` |
| macOS | Xcode Command Line Tools and `brew install cmake ninja` |

In the repository root, set `$env:CGO_ENABLED = '0'` in PowerShell or `export CGO_ENABLED=0` in a Unix shell. Then run

```sh
bun install --frozen-lockfile
go mod download
bun run typecheck
bun run build
bun run native
go vet ./...
go test ./...
```

Start `.\bin\fujihdr.exe` on Windows or `./bin/fujihdr` on Linux and macOS. The Go executable embeds the web bundle, so build it before running Go checks. The native build needs CMake 3.24 or later and downloads pinned sources into `.toolchain`. Set `CMAKE_BUILD_PARALLEL_LEVEL` to limit concurrent compilation. Rebuild the worker after native changes.

[CI](.github/workflows/ci.yml) builds the app and image worker on each OS, checks the code and runs both executables from the extracted package. Pushing a signed version tag such as `v0.1.0` publishes each package as soon as its own checks pass. The first passing platform creates the release with source and SHA-256 checksums. A successful retry adds any missing package and refreshes the checksums. Published ZIPs stay unchanged. Use the tag message for the release notes. For a release package, follow the [video build](scripts/build-video.sh) steps in CI and run `pwsh -File scripts/package.ps1` from a clean Git checkout. The platform ZIP and source ZIP appear in `bin`.
