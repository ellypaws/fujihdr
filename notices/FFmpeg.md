# FFmpeg and ffprobe

FujiHDR runs these standalone programs for video metadata, thumbnails and
playback. The bundled builds are licensed under GPL version 3 or later.
See the license texts under `notices/video/`.

The corresponding source archives and the copy of `build-video.sh` under
`source/video/` cover FFmpeg, libvpx, Opus and zimg. The script records the
exact Git revisions and build flags. It builds both executables using a native
compiler, CMake, Ninja, GNU Make, pkg-config, Autotools and NASM on x86-64.
The package also includes FFmpeg's generated configuration.
