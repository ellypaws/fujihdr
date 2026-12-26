#!/usr/bin/env bash
set -euo pipefail

tag="${GITHUB_REF_NAME:?}"
case "${TARGET:?}" in
  windows-x64|linux-x64|macos-arm64) ;;
  *) echo "Unknown platform: $TARGET" >&2; exit 1 ;;
esac
if [[ "$(git rev-parse "refs/tags/$tag^{commit}")" != "${GITHUB_SHA:?}" ]]; then
  echo "The version tag has moved. Refusing to mix builds." >&2
  exit 1
fi

binary="FujiHDR-$TARGET.zip"
source_zip=FujiHDR-source.zip
unzip -tq "$binary"
unzip -p "$binary" "source/$source_zip" > "$source_zip"
unzip -tq "$source_zip"

if gh release view "$tag" --json id >/dev/null; then
  # Keep previously published bytes even if a rerun rebuilt the same platform.
  mkdir published
  gh release download "$tag" --pattern 'FujiHDR-*.zip' --dir published
  for file in "$binary" "$source_zip"; do
    if [[ ! -f "published/$file" ]]; then
      gh release upload "$tag" "$file"
      cp "$file" published/
    fi
  done
  (cd published && sha256sum FujiHDR-*.zip) > SHA256SUMS.txt
  gh release upload "$tag" SHA256SUMS.txt --clobber
else
  sha256sum "$binary" "$source_zip" > SHA256SUMS.txt
  gh release create "$tag" --verify-tag --title "FujiHDR $tag" --notes-from-tag \
    "$binary" "$source_zip" SHA256SUMS.txt
fi
