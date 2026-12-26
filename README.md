# FujiHDR

FujiHDR turns a Fujifilm RAW + JPEG pair into an HDR photo you can view in a browser or export as a gain-map JPEG or HEIF. The camera JPEG supplies the color and tone. The RAF supplies highlight detail where the sensor still has it.

Run FujiHDR on the computer that holds your photos. Browse by day, compare a render with the original and send a batch to the export queue. A phone or tablet can use the same library through a browser.

## Start here

Download the ZIP for your computer from **Actions → CI → a successful run → Artifacts**. Extract the whole archive and keep the two executables together. Open a terminal in the extracted folder.

| Computer | Artifact | Start |
| --- | --- | --- |
| Windows x64 | `FujiHDR-windows-x64.zip` | `.\fujihdr.exe` |
| Linux x64 | `FujiHDR-linux-x64.zip` | `./fujihdr` |
| macOS on Apple silicon | `FujiHDR-macos-arm64.zip` | `./fujihdr` |

Keep the terminal open. If your browser does not open automatically, visit [FujiHDR on this computer](http://127.0.0.1:32117/). Press Ctrl+C in the terminal to stop. The CI builds are unsigned. You can also [build from source](#build-from-source).

By default FujiHDR listens on all interfaces and requires other devices to pair. For local use only, add `-listen 127.0.0.1` when starting it.

### Make your first HDR photo

1. Put a matching pair such as `DSCF0001.JPG` and `DSCF0001.RAF` in the same folder. Use an sRGB camera JPEG.
2. On the host computer, choose **Add folder**. Open a location or paste its full path, then confirm. **Library folders** lets you add more locations. Scanning includes subfolders. Removing a folder leaves its files on disk.
3. Open a day and choose a photo. Raise **Recover** while watching a bright area such as a sunlit path. Press Space to compare with the original. Use the arrow keys to move between photos.
4. Open **Queue** to set **HEIF** or **JPEG**, the destination folder and the filename pattern. Choose **Pick photos** or **Pick days**, select the items and choose **Export**. Existing filenames get a numbered suffix.

The queue's batch buttons follow the active folder, filters and day. Return to the day shelf for a batch across multiple days. Keep your export and data directories outside your photo folders.

### Navigate folders

Type part of a name to filter the current list. Use Up and Down to highlight a folder, Enter to open it, Tab to complete a name and Alt+Up to go up a level. Ctrl+Enter or Command+Enter confirms the current path. The drive icon returns to locations.

### What you can view

- JPEGs are visible on their own. A RAF needs its matching JPEG to appear. Choose **RAW pairs** to see photos with a RAW file.
- MOV, MP4 and M4V files appear alongside photos. For posters, metadata and playback conversion, put `ffmpeg` and `ffprobe` beside the executables or on your PATH. Otherwise playback depends on the browser's support for the source video.
- An HDR-capable screen and viewer can apply the gain map. An SDR viewer may show only the base image.

## Adjust highlights

| Control | Effect |
| --- | --- |
| Strength | Changes how much the gain map lifts highlights. |
| Headroom | Caps the lift in stops above SDR white. |
| Recover | Rebuilds bright areas of the base image from RAW data. At zero, the gain-map JPEG keeps the camera JPEG's compressed image scan. |
| Recover at full resolution | Replaces the quick preview after the full RAW finishes developing. |

Results depend on alignment and the sensor data. A clipped area can sometimes recover texture without its original hue. Where a fitted film look is unavailable or the sensor clips, FujiHDR uses the camera JPEG for color. If alignment fails, you can still view the original.

## Find animals, people and bright shots

The shelf offers capture order, newest first and filename sorting within each day. An optional local scan adds subject filters and clipping estimates.

Install [uv](https://docs.astral.sh/uv/), start FujiHDR and add your folders. In a second terminal in the extracted folder, run

```sh
uv run scripts/subjects.py
```

The first run downloads Python dependencies and [MegaDetector v6 compact](https://huggingface.co/lansing/MegaDetector-V6-yolov10-c-ONNX). Detection runs locally on thumbnails. Rerun after adding photos. Use the same `--port` and `--data` values as the server if you changed them. Use `--ipv6` for IPv6 loopback.

- Choose **Animals** or **People**, or sort by **Animals first**. Green labels mark animal detections and amber labels mark people alone.
- **Hide people** also excludes unscanned photos. Review the results before sharing because detection can miss people.
- **Most clipping** sorts by the fraction of thumbnail pixels with a color channel near white. Open a RAW pair to see how much detail is recoverable.

## View on another device

Open **Share FujiHDR** on the host. Choose the network, scan the QR code or copy the link, then tap **Open FujiHDR**. The linked screens button switches between synchronized and independent browsing.

| Connection | Setup |
| --- | --- |
| Home network | Connect both devices to the same network. Choose the correct adapter. Guest Wi-Fi may block connections between devices. |
| Private Tailscale network | Connect both devices to the same tailnet. Install the Tailscale CLI on the host and select **Tailscale**. |
| Internet | Expand **Share over the internet** and choose **Start public sharing**. This requires [Tailscale Funnel](https://tailscale.com/docs/features/tailscale-funnel) and HTTPS. Stop sharing in the same dialog. |

**Share only with people you trust.** Paired browsers can access the entire library, download originals with metadata, change settings and queue exports. Folder filters do not restrict access. To share a subset, start with a separate `-data` directory and add only the intended folders.

Pairing links expire after 15 minutes. Claiming one invalidates the current links. Remove a paired browser in the sharing dialog to revoke access. **Open without pairing** gives anyone who can reach the selected address access to the library. Choose **Require pairing** to close that link.

## Command line

Repeat `-library` to replace the saved folder list. Use `-headless` to skip launching a browser. For example, on Linux or macOS

```sh
./fujihdr -headless -library "$HOME/Pictures" -library "/mnt/archive" -port 32117
```

On Windows, you can also render and verify one gain-map JPEG directly from PowerShell

```pwsh
.\fujihdr.exe render -verify -recover 1 -out "D:\Exports" "D:\Camera\DSCF0001.RAF"
```

The same subcommand works with `./fujihdr` on Linux and macOS. The command looks for a sibling with the exact extension `.JPG` on case-sensitive filesystems. Use an existing output directory.

### Storage and network options

Settings, paired devices and cached renders live together. Set `-data` to keep them at a different location. The default export folder is `FujiHDR Exports` under your home directory. Use `-export` to set the initial destination.

| System | Default data folder |
| --- | --- |
| Windows | `%LOCALAPPDATA%\FujiHDR` |
| Linux | `$XDG_CACHE_HOME/FujiHDR`, normally `~/.cache/FujiHDR` |
| macOS | `~/Library/Caches/FujiHDR` |

- `-listen` binds to a specific interface IP. `-insecure` grants full access without pairing on every listening interface.
- `-tailscale-https` requests a tailnet certificate. Issuance records the machine name in public certificate logs. `-funnel` starts public sharing at launch with pairing required.
- A custom HTTPS reverse proxy must preserve the host, forward the protocol and client address and support WebSockets.
- Run `fujihdr -help` with the path to your executable for all options.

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

[CI](.github/workflows/ci.yml) builds the app and image worker on each OS, checks the code and runs both executables from the extracted package. To package locally, run `pwsh -File scripts/package.ps1` from a clean Git checkout after building. The platform ZIP and source ZIP appear in `bin`.

## Credits

The folder browser adapts [T3 Code](notices/T3-Code.txt). The counter and blur components adapt [React Bits](notices/React-Bits.md). The native worker uses LibRaw, libultrahdr, libjpeg-turbo, libheif and Kvazaar. The JPEG library includes work by the Independent JPEG Group. Binary packages include third-party notices and source files.
