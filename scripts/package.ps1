$ErrorActionPreference='Stop'
$env:CGO_ENABLED='0'
$PSNativeCommandUseErrorActionPreference=$true
$root=Split-Path -Parent $PSScriptRoot
Set-Location -LiteralPath $root
if(git status --porcelain){throw 'Build from a clean checkout before packaging.'}
$mod=go env GOMODCACHE
$goroot=go env GOROOT
$platform=go env GOOS
$arch=go env GOARCH
if($arch -eq 'amd64'){$arch='x64'}
if($platform -eq 'darwin'){$platform='macos'}
$suffix=if($IsWindows){'.exe'}else{''}
$package="FujiHDR-$platform-$arch"
function Add-PackageFile($zip,$src,$dest,[switch]$Executable){
 $entry=[IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zip,(Resolve-Path -LiteralPath $src).Path,$dest,[IO.Compression.CompressionLevel]::Optimal)
 if($Executable -and -not $IsWindows){$entry.ExternalAttributes=0x81ED -shl 16}
}
function Open-Package($name) {
 $file=[IO.File]::Create("$root/bin/$name.zip")
 [IO.Compression.ZipArchive]::new($file,[IO.Compression.ZipArchiveMode]::Create,$false)
}
$docs=@('docs/viewer.jpg','docs/library.jpg','docs/pair.svg')
$files=git ls-files --cached
$src=Open-Package 'FujiHDR-source'
try {
 foreach($f in $files) {
  if($f -notin $docs -and ($f -notmatch '^((cmd|pkg|src|native|scripts|notices)/.+|\.github/workflows/(ci|platform)\.yml|\.gitattributes|\.gitignore|README.md|BUILD.md|package.json|tsconfig.json|bun.lock|go.mod|go.sum|embed.go)$' -or $f -match '\.(jpg|raf|jpeg|png|mp4|tsbuildinfo|pem|key|env|zip|exe|log)$')){throw "unexpected file $f"}
  Add-PackageFile $src $f $f
 }
}finally{$src.Dispose()}
$third=@{
 'Go'="$goroot/LICENSE"
 'websocket'="$mod/github.com/coder/websocket@v1.8.15/LICENSE.txt"
 'go-qrcode'="$mod/github.com/skip2/go-qrcode@v0.0.0-20200617195104-da1b6568686e/LICENSE"
 'x-sys'="$mod/golang.org/x/sys@v0.51.0/LICENSE"
 'libheif'='.toolchain/src/libheif/COPYING'
 'libjpeg-turbo'='.toolchain/src/libjpeg-turbo/LICENSE.md'
 'ijg'='.toolchain/src/libjpeg-turbo/README.ijg'
 'LibRaw'='.toolchain/src/LibRaw/LICENSE.LGPL'
 'kvazaar'='.toolchain/src/kvazaar/LICENSE'
 'libultrahdr'='.toolchain/src/libultrahdr/LICENSE'
 'adobe-gain-map'='.toolchain/src/libultrahdr/adobe-hdr-gain-map-license/NOTICE'
 'image-io'='.toolchain/src/libultrahdr/third_party/image_io/LICENSE'
}
foreach($lib in 'preact','@preact/signals','@preact/signals-core','leaflet','lucide-preact'){$third[$lib.Replace('/','-')]="node_modules/$lib/LICENSE"}
$zip=Open-Package $package
try {
 $programs=if($IsMacOS){'FujiHDR.app/Contents/MacOS/'}else{''}
 if($IsMacOS){Add-PackageFile $zip 'scripts/FujiHDR-Info.plist' 'FujiHDR.app/Contents/Info.plist'}
 foreach($exe in "fujihdr$suffix","image-worker$suffix"){Add-PackageFile $zip "bin/$exe" "$programs$exe" -Executable}
 $video='.toolchain/video'
 foreach($exe in "ffmpeg$suffix","ffprobe$suffix"){
  Add-PackageFile $zip "$video/install/bin/$exe" "$programs$exe" -Executable
 }
 Add-PackageFile $zip 'notices/FFmpeg.md' 'notices/FFmpeg.md'
 Add-PackageFile $zip "$video/ffmpeg/COPYING.GPLv3" 'notices/video/FFmpeg-GPLv3.txt'
 Add-PackageFile $zip "$video/ffmpeg/LICENSE.md" 'notices/video/FFmpeg-LICENSE.md'
 Add-PackageFile $zip "$video/libvpx/LICENSE" 'notices/video/libvpx.txt'
 Add-PackageFile $zip "$video/libvpx/PATENTS" 'notices/video/libvpx-PATENTS.txt'
 Add-PackageFile $zip "$video/opus/COPYING" 'notices/video/Opus.txt'
 Add-PackageFile $zip "$video/opus/LICENSE_PLEASE_READ.txt" 'notices/video/Opus-IPR.txt'
 Add-PackageFile $zip "$video/zimg/COPYING" 'notices/video/zimg.txt'
 Add-PackageFile $zip 'scripts/build-video.sh' 'source/video/build-video.sh'
 Add-PackageFile $zip "$video/ffmpeg-build/config.h" 'source/video/ffmpeg-config.h'
 foreach($lib in 'ffmpeg','libvpx','opus','zimg'){
  Add-PackageFile $zip "$video/$lib-source.tar.gz" "source/video/$lib-source.tar.gz"
 }
 foreach($name in 'README.md','notices/T3-Code.txt','notices/React-Bits.md'){Add-PackageFile $zip $name $name}
 foreach($doc in $docs){Add-PackageFile $zip $doc $doc}
 foreach($e in $third.GetEnumerator()){Add-PackageFile $zip $e.Value "notices/$($e.Key).txt"}
 Add-PackageFile $zip 'bin/FujiHDR-source.zip' 'source/FujiHDR-source.zip'
 foreach($lib in 'libheif','LibRaw') {
  $tree=".toolchain/src/$lib"
  foreach($f in (git -C $tree ls-files)){
   if(Test-Path -LiteralPath "$tree/$f" -PathType Leaf){Add-PackageFile $zip "$tree/$f" "source/$lib/$f"}
  }
 }
}finally{$zip.Dispose()}
foreach($p in "bin/$package.zip",'bin/FujiHDR-source.zip'){
 $check=[IO.Compression.ZipFile]::OpenRead((Resolve-Path $p))
 try {
  $bad=$check.Entries | Where-Object { $_.FullName -match '(^|/)(\.git|\.agents|data|picks.json|\.env|catalog.json|DSCF[0-9]+\.)' -and $_.FullName -notmatch '^source/(libheif|LibRaw)/' -and $_.FullName -notin '.gitattributes','.gitignore','.github/workflows/ci.yml','.github/workflows/platform.yml' }
  if($bad){throw $bad.FullName}
  "$p $($check.Entries.Count) entries, $((Get-Item $p).Length) bytes"
 }finally{$check.Dispose()}
}
