# FujiHDR

[![Latest release](https://img.shields.io/github/v/release/ellypaws/fujihdr?label=Download&color=176952)](https://github.com/ellypaws/fujihdr/releases/latest)
[![Build status](https://github.com/ellypaws/fujihdr/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/ellypaws/fujihdr/actions/workflows/ci.yml)
[![Supported computers](https://img.shields.io/badge/Windows%20%7C%20Linux%20%7C%20macOS-303432)](#download)

**Browse your Fujifilm photos on your computer or phone.** Open a folder, pick a shot and bring back detail in bright skies, windows or sunlit pavement. Your photos stay on your computer unless you choose to share them.

![Illustration of the FujiHDR viewer showing a deer on a computer and a linked phone](docs/viewer.jpg)

## Download

Choose your computer, then **extract the ZIP**. Keep both programs in the same folder.

| Computer | Download | How to open it |
| --- | --- | --- |
| Windows | [Windows x64](https://github.com/ellypaws/fujihdr/releases/latest/download/FujiHDR-windows-x64.zip) | Double-click `fujihdr.exe`. |
| Mac with Apple silicon | [macOS ARM64](https://github.com/ellypaws/fujihdr/releases/latest/download/FujiHDR-macos-arm64.zip) | Open Terminal in the extracted folder and run `./fujihdr`. |
| Linux | [Linux x64](https://github.com/ellypaws/fujihdr/releases/latest/download/FujiHDR-linux-x64.zip) | Open a terminal in the extracted folder and run `./fujihdr`. |

FujiHDR opens in your browser. If it doesn't, [open FujiHDR on this computer](http://127.0.0.1:32117/). Leave the terminal window open while you browse. Press Ctrl+C there to quit.

The programs are unsigned, so your system may show a warning. You can [check the download against its checksum](https://github.com/ellypaws/fujihdr/releases/latest/download/SHA256SUMS.txt) or [build it yourself](#build-from-source).

## Your first photo

1. Click **Add folder** and choose a folder of photos. FujiHDR includes its subfolders. Use **Library folders** to add another drive or remove a folder without deleting any photos.
2. Open a day, then a photo. Use the arrow keys to move between shots.
3. Try **Recover** on a bright part of the picture. Press Space to compare with the camera JPEG.
4. To save a copy, click the checklist icon to open **Queue** and choose the destination and format. Start with **JPEG** for easy sharing. Go back to the grid, click **Pick photos**, select your shots and click **Export**.

![Illustration of a day in FujiHDR with four photos, filenames and optional animal labels](docs/library.jpg)

### Which files do I need?

You can browse JPEGs right away. For HDR, set your Fujifilm camera to **RAW + JPEG** and copy both files into the same folder. Keep the matching names.

![A matching pair of files. DSCF0001.JPG supplies the camera colors and DSCF0001.RAF supplies detail in bright areas.](docs/pair.svg)

Choose **RAW pairs** to find photos that have both files. For best results, use sRGB camera JPEGs. A RAW file on its own won't appear.

An HDR photo stores extra information about how bright each part of the picture should be. Compatible screens and apps use this information to show brighter highlights. Other viewers can still show the standard image. You can save either a gain-map JPEG or a HEIF file.

## Open the same photos on your phone

1. Connect your phone and computer to the same Wi-Fi.
2. On your computer, click the phone icon to open **Share FujiHDR** and choose **Home network**.
3. Scan the QR code with your phone and tap **Open FujiHDR**. Use the linked screens button to follow the computer or browse independently.

**Only pair devices you trust.** They can see every folder in the library, download originals with metadata, change settings and start exports. Remove a device in **Share FujiHDR** to revoke its access. Use a separate library if you only want to share some photos.

<details>
<summary>Other networks, pairing and troubleshooting</summary>

Pairing links expire after 15 minutes. Using one invalidates the other current links. If your phone can't connect, check the selected network adapter and firewall. Guest Wi-Fi can block connections between devices.

- **Tailscale** works when both devices are on your private tailnet and the computer has the Tailscale command-line tool.
- **Share over the internet** uses [Tailscale Funnel](https://tailscale.com/docs/features/tailscale-funnel) and requires HTTPS. Start and stop public sharing in the same dialog.
- **Open without pairing** lets anyone who can reach that address use your library. Choose **Require pairing** to close the link.

By default, FujiHDR listens on all interfaces and requires other devices to pair. Start it with `-listen 127.0.0.1` for local use only.

</details>

## More ways to browse

<details>
<summary>Find animals, people or photos with bright highlights</summary>

The shelf offers capture order, newest first and filename sorting within each day. An optional local scan adds subject filters and clipping estimates.

Install [uv](https://docs.astral.sh/uv/), start FujiHDR and add your folders. In a second terminal in the extracted folder, run

```sh
uv run scripts/subjects.py
```

The first run downloads Python dependencies and [MegaDetector v6 compact](https://huggingface.co/lansing/MegaDetector-V6-yolov10-c-ONNX). Detection runs locally on thumbnails. Rerun after adding photos. Use the same `--port` and `--data` values as the server if you changed them. Use `--ipv6` for IPv6 loopback.

- Choose **Animals** or **People**, or sort by **Animals first**. Green labels mark animal detections and amber labels mark people alone.
- **Hide people** also excludes unscanned photos. Review the results before sharing because detection can miss people.
- **Most clipping** sorts by the fraction of thumbnail pixels with a color channel near white. Open a RAW pair to see how much detail is recoverable.

</details>

<details>
<summary>Adjust highlights, choose photos and export a batch</summary>

| Control | What it changes |
| --- | --- |
| Strength | How much the HDR version brightens highlights. |
| Headroom | How far highlights can go above standard white, measured in stops. |
| Recover | How much bright detail to rebuild from the RAW file, even on a standard screen. At zero, the HDR JPEG keeps the original compressed image scan. |
| Recover at full resolution | Replaces the quick preview when the full RAW finishes processing. |

The sensor must have recorded detail for FujiHDR to recover it. Sometimes it can restore texture without restoring the original hue. If the files don't line up, you can still view the camera JPEG.

Use **Pick days** to export several days at once. The queue's batch buttons follow your current filters and the open day. Return to the day shelf to work across days. Existing filenames get a numbered suffix.

</details>

<details>
<summary>Folder shortcuts and video playback</summary>

Type part of a folder name to narrow the list. Up and Down highlight a folder, Enter opens it and Tab completes a name. Alt+Up goes to the parent. Ctrl+Enter or Command+Enter confirms the path. The drive icon returns to locations.

MOV, MP4 and M4V files appear alongside photos. For video thumbnails, metadata and playback conversion, put `ffmpeg` and `ffprobe` beside the executables or on your PATH. Otherwise playback depends on the browser's support for the source video.

</details>

<details>
<summary>Command line, storage and network settings</summary>

Keep your export and data directories outside the photo library. To share a subset, use a separate `-data` directory and add only the intended folders.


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

</details>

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

[CI](.github/workflows/ci.yml) builds the app and image worker on each OS, checks the code and runs both executables from the extracted package. Pushing a signed version tag such as `v0.1.0` publishes those packages and their SHA-256 checksums to GitHub Releases after all three builds pass. Use the tag message for the release notes. To package locally, run `pwsh -File scripts/package.ps1` from a clean Git checkout after building. The platform ZIP and source ZIP appear in `bin`.

## Credits

The folder browser adapts [T3 Code](notices/T3-Code.txt). The counter and blur components adapt [React Bits](notices/React-Bits.md). The native worker uses LibRaw, libultrahdr, libjpeg-turbo, libheif and Kvazaar. The JPEG library includes work by the Independent JPEG Group. Binary packages include third-party notices and source files.
