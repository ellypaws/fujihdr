# FujiHDR

[![Latest release](https://img.shields.io/github/v/release/ellypaws/fujihdr?label=Download&color=176952)](https://github.com/ellypaws/fujihdr/releases/latest)
[![Build status](https://github.com/ellypaws/fujihdr/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/ellypaws/fujihdr/actions/workflows/ci.yml)
[![Supported computers](https://img.shields.io/badge/Windows%20%7C%20Linux%20%7C%20macOS-303432)](#download)

**Browse your Fujifilm photos on your computer or phone.** Open a folder, pick a shot and bring back detail in bright skies, windows or sunlit pavement. Your photos stay on your computer unless you choose to share them.

![Illustration of the FujiHDR viewer showing a deer on a computer and a linked phone](docs/viewer.jpg)

## Download

Choose your computer, then **extract the ZIP**. Keep the extracted folder together. Downloads appear as each build passes. If yours is missing, check [earlier releases](https://github.com/ellypaws/fujihdr/releases) for your computer.

| Computer | Download | How to open it |
| --- | --- | --- |
| Windows | [Windows x64](https://github.com/ellypaws/fujihdr/releases/latest/download/FujiHDR-windows-x64.zip) | Double-click `fujihdr.exe`. |
| Mac with Apple silicon | [macOS ARM64](https://github.com/ellypaws/fujihdr/releases/latest/download/FujiHDR-macos-arm64.zip) | Double-click **FujiHDR.app**. |
| Linux | [Linux x64](https://github.com/ellypaws/fujihdr/releases/latest/download/FujiHDR-linux-x64.zip) | Open **fujihdr** and choose **Run as a Program** if asked. |

FujiHDR opens in your browser. If you closed the tab, reopen the app or [return to your photos](http://127.0.0.1:32117/). To stop sharing and close the app, use the power button on the day shelf and confirm **Quit FujiHDR**.

Your computer may warn you about an unsigned download. On a Mac, look for FujiHDR under **System Settings → Privacy & Security** if it won’t open. Only open a download you trust.

## Your first photo

1. Click **Add folder** and choose a folder of photos. FujiHDR includes its subfolders. Use **Library folders** to add another drive or remove a folder without deleting any photos.
2. Open a day, then a photo. Use the arrow keys to move between shots.
3. With a RAW photo, FujiHDR automatically brings back bright detail. Give it a few seconds, then press Space to compare with the camera image. Adjust **Recover** to taste.
4. To save a copy, choose **Settings → Exports** on the day shelf. Pick a destination and choose **JPEG** for easy sharing. Open a day, click **Pick photos**, select your shots and click **Export**.

![Illustration of a day in FujiHDR with four photos, filenames and optional animal labels](docs/library.jpg)

### Which files do I need?

**A RAF file on its own is enough.** Choose **RAW photos** to see everything FujiHDR can develop.

| What you copied from the camera | What happens |
| --- | --- |
| RAF | FujiHDR uses the small picture inside the file for browsing and matching the camera’s tones. It develops the full image from the sensor data. |
| RAF and JPEG | Keep them in the same folder with matching names. You’ll see one photo. FujiHDR keeps the camera’s look and rebuilds bright areas from the RAF. |
| JPEG | You can browse, tag and download the photo. Recovering lost highlights needs the RAF. |

An HDR photo stores extra information about how bright each part of the picture should be. Compatible screens and apps use this information to show brighter highlights. Other viewers can still show the standard image. You can save either a gain-map JPEG or a HEIF file.

## Share only a few folders

1. On your computer, open **Settings → Libraries → New library**. Give it a name, such as Family trip.
2. Select the folders you want to share. Choose **Add another folder** to include photos from another location. Each folder includes its subfolders.
3. Choose **Create and open**. The new library starts private. Check that it contains the photos you intended.
4. Open **Settings → Sharing**, choose **All networks** or a specific network, leave **Require pairing** on and choose **Save and reconnect**.
5. Under **Sharing**, choose **Pair a phone or manage devices** and scan the code. To return to your own library, select it in **Settings → Libraries**.

Only the open library is available. A phone paired to one library needs its own pairing for another. Filters such as **Hide people** only change what you see on screen.

## Open the same photos on your phone

1. Connect your phone and computer to the same Wi-Fi.
2. On your computer, click the phone icon to open **Share FujiHDR** and choose **Home network**. If sharing is off, choose **Open sharing settings**, select a network and save.
3. Scan the QR code with your phone and tap **Open FujiHDR**. Use the linked screens button to follow the computer or browse independently.

**Only pair devices you trust.** They can see every folder in the library, download originals with metadata including standalone RAF files, change settings and start exports. Remove a device in **Share FujiHDR** to revoke its access. Choose **Only this computer** under **Settings → Sharing** to turn off network access.

<details>
<summary>Other networks, pairing and troubleshooting</summary>

Pairing links expire after 15 minutes. Using one invalidates the other current links. If your phone can't connect, check the selected network adapter and firewall. Guest Wi-Fi can block connections between devices.

- **Tailscale** appears when the computer is connected to Tailscale. Sign in to the same private network on your phone.
- **Share over the internet** uses [Tailscale Funnel](https://tailscale.com/docs/features/tailscale-funnel) and requires HTTPS. Start and stop public sharing in the same dialog.
- **Open without pairing** lets anyone who can reach that address use your library. Choose **Require pairing** to close the link.

Other devices need a pairing link by default.

</details>

## More ways to browse

### Find animals, people or very bright photos

1. On the computer running FujiHDR, click **Find animals and people** on the day shelf.
2. The first scan needs internet to download the detector. FujiHDR checks thumbnails on your computer and saves the results. Choose **Pause tagging** to finish the current batch and keep the results. Start again any time to check the remaining photos.
3. Choose **Animals**, **People** or **Animals first**. Green marks animals and amber marks people alone. Choose **Most clipping** to find pictures with bright areas that may have lost detail.

**Hide people** also hides photos that haven’t been checked. The detector can miss people, so check your picks before sharing.

<details>
<summary>Adjust highlights, choose photos and export a batch</summary>

| Control | What it changes |
| --- | --- |
| Strength | How much the HDR version brightens highlights. |
| Headroom | How far highlights can go above standard white, measured in stops. |
| Recover | How much bright detail to rebuild from the RAW file, even on a standard screen. With a matching JPEG, zero keeps its original image data. |
| Recover at full resolution | With a matching JPEG, the first preview sharpens once the RAW finishes processing. This is on by default. A standalone RAF always uses full resolution. |

The sensor must have recorded detail for FujiHDR to recover it. If a color channel clipped, its color is an estimate. If every channel clipped, the original texture is gone. Use sRGB on the camera for best results. FujiHDR needs a readable camera preview inside a standalone RAF.

Use **Pick days** to export several days at once. The queue's batch buttons follow your current filters and the open day. Return to the day shelf to work across days. Existing filenames get a numbered suffix.

</details>

<details>
<summary>Folder shortcuts and video playback</summary>

Choose **Locations** to jump to your home folder, Pictures or a drive. Use **New folder** to name a destination when saving copies. Type part of a folder name to narrow the list. Up and Down highlight a folder, Enter opens it and Tab completes a name. Alt+Up goes to the parent. Ctrl+Enter or Command+Enter confirms the path. The drive icon returns to locations.

MOV, MP4 and M4V files appear alongside photos. The download includes the video tools for thumbnails and playback.

</details>

## Settings

Open the gear on the computer running FujiHDR.

| Section | What you can change |
| --- | --- |
| **Libraries** | Create, rename or switch libraries. Choose which folders appear and where to keep settings and previews. |
| **Exports** | Choose JPEG or HEIF, the destination folder, how to group copies and how many photos to process at once. |
| **Sharing** | Limit access to this computer, choose a network, require pairing or set up Tailscale sharing. |
| **Advanced** | Choose whether to open the browser at startup, change the port or match colors to your camera. |

To check a single photo, open it and choose **Check HDR**. To check each export automatically, turn on **Check HDR before export** in **Exports**. FujiHDR decodes the HDR image and compares its brightness with the intended result before saving the copy.

### Keep previews on another drive

In **Libraries**, choose **Change library storage** and pick a folder on the drive. FujiHDR creates a separate folder inside it, copies settings and pairings, and rebuilds previews as needed. Your original photos and previous storage stay in place. Use **Open saved library** to reopen an existing FujiHDR settings folder. Only open libraries you trust, since they can resume unfinished exports.

### Match your camera’s colors

In **Advanced**, choose a folder containing matching RAF and JPEG files. Select the film simulation and choose **Measure**. FujiHDR compares the results against samples it held back. A lower error means the colors are closer to your JPEGs. Choose **Use these colors** to apply the result in the current library. You can download the profile or restore the default.

## Photo processing libraries

- [LibRaw](https://www.libraw.org/) reads the sensor data in RAF files.
- [libjpeg-turbo](https://libjpeg-turbo.org/) reads and writes JPEG images.
- [libultrahdr](https://github.com/google/libultrahdr) combines the standard image and HDR gain map.
- [libheif](https://github.com/strukturag/libheif) and [Kvazaar](https://github.com/ultravideo/kvazaar) encode HEIF photos.
