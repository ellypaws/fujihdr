# FujiHDR

Browse a photo library on a Windows PC, a phone or both. FujiHDR builds an HDR gain map from a Fujifilm RAF and its matching camera JPEG. The JPEG supplies the camera look. The RAW file supplies extra highlight detail.

## Start on Windows

Extract the Windows x64 package to a folder. Keep `fujihdr.exe` and `image-worker.exe` together. Run `fujihdr.exe` and leave its terminal open while you browse. If the page does not open, visit [FujiHDR on this PC](http://127.0.0.1:32117/).

1. Choose **Add folder**. Select a drive or paste a full path. Enter opens a folder, Alt+Up goes to its parent, Tab completes a name and Ctrl+Enter accepts the folder.
2. Use **Library folders** to add more locations. Subfolders are included. Removing a location leaves the files on disk. **All folders** narrows the gallery to a folder and its descendants.
3. Open a day and then a photo. Use the grid controls to change density or show filenames. Arrow keys move between shots, Space compares renditions and Escape goes back. Tap the image to hide controls.
4. Open the queue to choose gain-map JPEG or HEIF, the export destination and the filename pattern. Select photos or entire days for a batch. Existing filenames get numbered suffixes.

For HDR, keep each pair together, for example `DSCF0001.JPG` and `DSCF0001.RAF`. Use sRGB camera JPEGs. JPEGs without a RAW file remain viewable. A RAW without its matching JPEG does not appear. The library also recognizes MOV, MP4 and M4V. Put `ffmpeg.exe` and `ffprobe.exe` beside the app or on PATH for video metadata, posters and playback conversion. Without FFmpeg, playback depends on the browser's support for the original file.

## Find photos

The shelf groups photos by day. Choose a folder, switch from **All media** to **RAW pairs**, or change the sort order within each day. The queue's render and export buttons show how many photos they will process. They follow the current filters and the open day. Return to the shelf for a batch spanning multiple days.

For optional subject filters, install [uv](https://docs.astral.sh/uv/) on the host. Start FujiHDR, add folders, then run this in PowerShell from the extracted folder.

```pwsh
uv run scripts/subjects.py
```

The first run downloads Python dependencies and the [MegaDetector v6 compact model](https://huggingface.co/lansing/MegaDetector-V6-yolov10-c-ONNX). The model runs locally on camera thumbnails. Photos stay on the host. Rerun after adding photos. Pass `--port` and `--data` if you changed the server defaults, and `--ipv6` for an IPv6-only server.

Choose **Animals**, **People**, **Hide people**, **Animals first** or **Most clipping** on the shelf. Green and amber labels mark detections in the grid. Hide people excludes unscanned files too. Check for missed people before sharing. Clipping estimates how much of a thumbnail has a channel near white. Only a RAW render can show what can be recovered.

## Compare highlights

**Strength** controls the lift and **Headroom** caps it in stops. At zero **Recover**, the HDR JPEG keeps the original compressed image scan. Raising **Recover** also rebuilds the base image. The full-resolution option replaces the quick preview after the RAW finishes developing. **Original** shows the camera JPEG. A display or browser with limited HDR support may show only the base image.

Recovery depends on the alignment of the pair and what the sensor retained. Where a fitted film look is unavailable or the sensor clips, the camera JPEG supplies color. A white patch may recover texture without recovering hue. If the pair cannot be aligned, the original stays available.

## Connect a device

Open **Share FujiHDR** on the host PC. On the same home network, scan the QR code or copy the link, then tap **Open FujiHDR**. Choose a different adapter if the PC has several networks. Allow the app through Windows Firewall on trusted private networks. Guest Wi-Fi can block connections between devices.

On a private tailnet, connect both devices to Tailscale and choose **Tailscale** in the dialog. For internet access, expand **Share over the internet** and choose **Start public sharing** to use [Tailscale Funnel](https://tailscale.com/docs/features/tailscale-funnel). It needs a connected Tailscale installation with HTTPS and Funnel enabled. Stop sharing in the same dialog. A custom HTTPS reverse proxy must preserve the host, forward the protocol and client address and support WebSockets.

Pairing links expire after 15 minutes. A successful claim spends the current links. Paired browsers can see the entire library, download originals with metadata, edit settings and queue exports. Folder filters are for browsing. Use a separate library for sharing a subset. Remove a paired device in the dialog to revoke access. The linked screens button switches between synchronized and independent browsing.

## Share without pairing

1. Open **Share FujiHDR**.
2. Choose **Home network** or the network your other device uses.
3. Select **Open without pairing** and scan the QR code or copy the link.

Anyone who can reach that address can open the library. To close the link, choose **Require pairing** or quit FujiHDR.

## Command line

From the extracted folder in PowerShell, repeat `-library` to replace the saved folder list.

```pwsh
.\fujihdr.exe -library "D:\Camera" -library "E:\Archive" -port 32117
.\fujihdr.exe -headless -data "D:\FujiHDR data" -export "D:\Exports"
.\fujihdr.exe render -verify -recover 1 -out "D:\Exports" "D:\Camera\DSCF0001.RAF"
```

Settings, paired devices and cached files normally live under `%LOCALAPPDATA%\FujiHDR`. The initial export destination is `FujiHDR Exports` in your home folder. To reuse an earlier installation, pass its data directory with `-data`. Keep data and exports outside the library.

Use `-tailscale-https` for a tailnet certificate. Certificate issuance records the machine name in public certificate logs. Use `-funnel` to start public sharing at launch. Pairing stays on by default. For headless installations, `-insecure` grants full access without pairing on all listening interfaces. To limit listening to one network interface, pass `-listen 192.168.1.42` with that interface's IP. Run `fujihdr.exe -help` for all options.

To stay on this PC, use `-listen 127.0.0.1`.

## Build from source

Use Windows x64 with Git, Bun, Go 1.27.3 and Zig on PATH. The native build was checked with Zig `0.15.0-dev.847+850655f06`. Run in the source folder.

```pwsh
$env:CGO_ENABLED = '0'
bun install --frozen-lockfile
bun run native
bun run typecheck
bun run build
go test ./...
go vet ./...
.\bin\fujihdr.exe
```

The native build downloads pinned sources and tools into `.toolchain`. Set `CMAKE_BUILD_PARALLEL_LEVEL` to limit concurrent compilation further. Rebuild the worker after native changes. The Go executable embeds the web bundle.

To package the completed build from a clean Git checkout, run `pwsh -File scripts/package.ps1`. The two ZIPs go in `bin`.

The folder browser adapts [T3 Code](notices/T3-Code.txt). The counter and blur components adapt [React Bits](notices/React-Bits.md). The native worker uses LibRaw, libultrahdr, libjpeg-turbo, libheif and Kvazaar. The JPEG library includes work by the Independent JPEG Group.
