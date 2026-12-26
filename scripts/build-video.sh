#!/usr/bin/env bash
set -euo pipefail

# The release includes exact source archives alongside this script.
script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
build_dir="${1:-$script_dir/../.toolchain/video}"
mkdir -p "$build_dir"
cd "$build_dir"
work="$PWD"
prefix="$work/install"
mkdir -p "$prefix"
jobs="${CMAKE_BUILD_PARALLEL_LEVEL:-4}"

fetch() {
  local project="$1" repository="$2" revision="$3"
  local archive="$project-source.tar.gz"
  if [[ -f "$script_dir/$archive" ]]; then
    tar -xzf "$script_dir/$archive"
    if [[ "$script_dir" != "$work" ]]; then
      cp "$script_dir/$archive" "$work/$archive"
    fi
    return
  fi
  git init -q "$project"
  git -C "$project" config core.autocrlf false
  git -C "$project" fetch --depth=1 "https://github.com/$repository.git" "$revision"
  git -C "$project" checkout --detach "$revision"
  git -C "$project" archive --format=tar.gz --prefix="$project/" \
    -o "$work/$archive" "$revision"
}

fetch ffmpeg FFmpeg/FFmpeg 239f2c733de417201d7ad3b3b8b0d9b63285b2b1
fetch libvpx webmproject/libvpx 1024874c5919305883187e2953de8fcb4c3d7fa6
fetch opus xiph/opus ddbe48383984d56acd9e1ab6a090c54ca6b735a6
fetch zimg sekrit-twc/zimg f819b14e8f39d1282400b0d9543e8ef73c1b2bbd

export PKG_CONFIG_PATH="$prefix/lib/pkgconfig"
export PKG_CONFIG_LIBDIR="$PKG_CONFIG_PATH"
link_flags=()
case "$(uname -s)" in
  Darwin) link_flags+=(--extra-libs=-lc++) ;;
  MINGW*|UCRT*) link_flags+=(--extra-libs=-lstdc++ --extra-ldflags=-static) ;;
  Linux) link_flags+=("--extra-libs=-lstdc++ -lm") ;;
  *) echo 'Run the video build on macOS, Linux or MSYS2 UCRT64.' >&2; exit 1 ;;
esac

cmake -S opus -B opus-build -G Ninja -DCMAKE_BUILD_TYPE=Release \
  -DCMAKE_INSTALL_PREFIX="$prefix" -DCMAKE_INSTALL_LIBDIR=lib -DBUILD_SHARED_LIBS=OFF
cmake --build opus-build --parallel "$jobs"
cmake --install opus-build

(
  mkdir -p libvpx-build
  cd libvpx-build
  ../libvpx/configure --prefix="$prefix" --disable-examples --disable-tools \
    --disable-docs --disable-unit-tests --enable-vp9-highbitdepth
  make -j"$jobs"
  make install
)
(
  cd zimg
  autoreconf -fi
  ./configure --prefix="$prefix" --disable-shared --enable-static
  make -j"$jobs"
  make install
)
(
  mkdir -p ffmpeg-build
  cd ffmpeg-build
  ../ffmpeg/configure --prefix="$prefix" --disable-autodetect --disable-shared \
    --enable-static --enable-gpl --enable-version3 --disable-doc --disable-debug --disable-ffplay \
    --disable-encoders --enable-encoder=aac,mjpeg,libvpx_vp9,libopus \
    --disable-network --enable-libvpx --enable-libopus --enable-libzimg \
    --pkg-config-flags=--static "${link_flags[@]}"
  make -j"$jobs"
  make install
)
