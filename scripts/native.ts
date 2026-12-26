// Windows uses Zig and pinned build tools. Unix uses the host compiler, CMake and Ninja.
import { which } from "bun";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { availableParallelism } from "node:os";

const root = resolve(import.meta.dirname, "..");
const toolchain = join(root, ".toolchain");

type Tool = { name: string; url: string; sha256: string; strip: number; probe: string };

const TOOLS: Tool[] = [
  {
    name: "cmake",
    url: "https://github.com/Kitware/CMake/releases/download/v4.5.1/cmake-4.5.1-windows-x86_64.zip",
    sha256: "bfe6eadb245dc8213e0d3feea316b520cb2aae92f5667ffd76059ba6b05c430c",
    strip: 1,
    probe: "bin/cmake.exe",
  },
  {
    name: "ninja",
    url: "https://github.com/ninja-build/ninja/releases/download/v1.13.2/ninja-win.zip",
    sha256: "07fc8261b42b20e71d1720b39068c2e14ffcee6396b76fb7a795fb460b78dc65",
    strip: 0,
    probe: "ninja.exe",
  },
];

const SOURCES = [
  { name: "LibRaw", url: "https://github.com/LibRaw/LibRaw.git", commit: "cf02d66eb5c19d4e46df7aee0582e47a4918509a" },
  {
    name: "libultrahdr",
    url: "https://github.com/google/libultrahdr.git",
    commit: "e5f5a022fe96fc4dc2ee35c19f733a50df807abe",
  },
  {
    name: "libjpeg-turbo",
    url: "https://github.com/libjpeg-turbo/libjpeg-turbo.git",
    commit: "7b4993786d856cbccabfc0ed2f923ba000e326cc",
  },
  {
    name: "libheif",
    url: "https://github.com/strukturag/libheif.git",
    commit: "4a3f74bc593ebfc29becc1ed5dd0a61cc66d40e1",
  },
  {
    name: "kvazaar",
    url: "https://github.com/ultravideo/kvazaar.git",
    commit: "6040962bed5cc68c5ad01234c38c08b8b2822068",
  },
];

const windows = process.platform === "win32";
const zig = windows ? process.env.ZIG_EXE ?? which("zig") : "";
if (windows && !zig) throw new Error("zig is not on PATH. Install it, or set ZIG_EXE to its path.");

const env = {
  ...process.env,
  ZIG_EXE: zig ?? "",
  ZIG_WRAPPERS: join(toolchain, "bin"),
  // Zig can start several processes per compile on Windows.
  CMAKE_BUILD_PARALLEL_LEVEL: process.env.CMAKE_BUILD_PARALLEL_LEVEL || String(Math.min(6, availableParallelism())),
};

const run = (command: string, args: string[], cwd = root): void => {
  const result = spawnSync(command, args, { cwd, env, stdio: "inherit" });
  if (result.status !== 0) throw new Error(`${command} ${args.join(" ")} failed`);
};

const capture = (command: string, args: string[], cwd: string): string =>
  spawnSync(command, args, { cwd, env, encoding: "utf8" }).stdout.trim();

// Windows ships bsdtar, which reads zip files. The tar that Git Bash puts first on PATH does not.
const tar = join(process.env.SystemRoot ?? "C:/Windows", "System32", "tar.exe");

for (const tool of windows ? TOOLS : []) {
  const dir = join(toolchain, tool.name);
  if (existsSync(join(dir, tool.probe))) continue;
  const archive = join(toolchain, "dl", `${tool.name}.zip`);
  mkdirSync(join(toolchain, "dl"), { recursive: true });
  if (!existsSync(archive)) {
    console.log(`downloading ${tool.url}`);
    const res = await fetch(tool.url);
    if (!res.ok) throw new Error(`${tool.url}: ${res.status}`);
    writeFileSync(archive, new Uint8Array(await res.arrayBuffer()));
  }
  const sum = createHash("sha256").update(readFileSync(archive)).digest("hex");
  if (sum !== tool.sha256) throw new Error(`${archive} has sha256 ${sum}, expected ${tool.sha256}`);
  mkdirSync(dir, { recursive: true });
  run(tar, ["-xf", archive, "-C", dir, `--strip-components=${tool.strip}`]);
}

for (const source of SOURCES) {
  const dir = join(toolchain, "src", source.name);
  if (!existsSync(join(dir, ".git"))) {
    mkdirSync(dir, { recursive: true });
    run("git", ["init", "--quiet"], dir);
    run("git", ["remote", "add", "origin", source.url], dir);
    run("git", ["fetch", "--quiet", "--depth", "1", "origin", source.commit], dir);
    run("git", ["checkout", "--quiet", "--detach", "FETCH_HEAD"], dir);
  }
  const head = capture("git", ["rev-parse", "HEAD"], dir);
  if (head !== source.commit) throw new Error(`${dir} is at ${head}, expected ${source.commit}`);
}

// libultrahdr carries the libheif change that writes a gain map beside the base image. The
// second patch makes the files readable outside libheif. Kvazaar's parameter sets are listed
// once, since Windows rejects the second listing. Each stream names the HEVC level its size
// needs. A gain map over a tiled image records that image's size.
const heifSource = join(toolchain, "src", "libheif");
// A source ZIP may have been packed with different Git line endings than this checkout.
const upstream = join(toolchain, "src", "libultrahdr", "cmake", "patches", "libheif_pr1503.patch");
const local = join(toolchain, "libheif.patch");
const eol = readFileSync(upstream, "utf8").includes("\r\n") ? "\r\n" : "\n";
writeFileSync(local, readFileSync(join(root, "native", "patches", "libheif.patch"), "utf8").replace(/\r?\n/g, eol));
const heifPatches = [upstream, local];
// The second patch changes lines the first one adds, so the first only reads as applied while
// the second is not. The last patch found in place therefore stands for those before it.
const applied = heifPatches.findLastIndex(
  (patch) => spawnSync("git", ["apply", "--reverse", "--check", patch], { cwd: heifSource }).status === 0,
);
for (const patch of heifPatches.slice(applied + 1)) run("git", ["apply", patch], heifSource);

if (windows) {
  mkdirSync(join(toolchain, "bin"), { recursive: true });
  writeFileSync(join(toolchain, "bin", "zig-ar.cmd"), '@"%ZIG_EXE%" ar %*\r\n');
  writeFileSync(join(toolchain, "bin", "zig-ranlib.cmd"), '@"%ZIG_EXE%" ranlib %*\r\n');
}

const cmake = windows ? join(toolchain, "cmake", "bin", "cmake.exe") : "cmake";
const prefix = join(toolchain, "prefix");

const configure = (source: string, build: string, options: string[]): void =>
  run(cmake, [
    "-S",
    source,
    "-B",
    build,
    "-G",
    "Ninja",
    ...(windows ? [
      `-DCMAKE_MAKE_PROGRAM=${join(toolchain, "ninja", "ninja.exe")}`,
      `-DCMAKE_TOOLCHAIN_FILE=${join(root, "native", "zig-toolchain.cmake")}`,
      `-DZIG=${zig}`,
    ] : []),
    "-DCMAKE_BUILD_TYPE=Release",
    ...options,
  ]);

const jpegBuild = join(toolchain, "build", "libjpeg-turbo");
configure(join(toolchain, "src", "libjpeg-turbo"), jpegBuild, [
  "-DCMAKE_INSTALL_LIBDIR=lib",
  "-DENABLE_SHARED=OFF",
  "-DENABLE_STATIC=ON",
  "-DWITH_SIMD=OFF",
  "-DWITH_TURBOJPEG=OFF",
  "-DWITH_TOOLS=OFF",
  "-DWITH_TESTS=OFF",
  `-DCMAKE_INSTALL_PREFIX=${prefix}`,
]);
run(cmake, ["--build", jpegBuild]);
run(cmake, ["--install", jpegBuild]);

// Kvazaar is the HEVC encoder behind HEIF output. Its own build files pass flags zig's clang
// rejects, so native/kvazaar compiles its sources.
const kvazaarSource = join(toolchain, "src", "kvazaar");
const kvazaarBuild = join(toolchain, "build", "kvazaar");
configure(join(root, "native", "kvazaar"), kvazaarBuild, [`-DSRC=${kvazaarSource}`]);
run(cmake, ["--build", kvazaarBuild]);

const heifBuild = join(toolchain, "build", "libheif");
configure(heifSource, heifBuild, [
  "-DBUILD_SHARED_LIBS=OFF",
  "-DBUILD_TESTING=OFF",
  "-DENABLE_PLUGIN_LOADING=OFF",
  "-DWITH_EXPERIMENTAL_GAIN_MAP=ON",
  "-DWITH_KVAZAAR=ON",
  `-DKVAZAAR_INCLUDE_DIR=${join(kvazaarSource, "src")}`,
  `-DKVAZAAR_LIBRARY=${join(kvazaarBuild, "libkvazaar.a")}`,
  "-DCMAKE_CXX_FLAGS=-DKVZ_STATIC_LIB",
  ...[
    "DOCS",
    "EXAMPLES",
    "GDK_PIXBUF",
    "LIBSHARPYUV",
    "JPEG_DECODER",
    "JPEG_ENCODER",
    "OpenJPEG_ENCODER",
    "OpenJPEG_DECODER",
    "OPENJPH_ENCODER",
    "FFMPEG_DECODER",
    "LIBDE265",
    "X265",
    "AOM_DECODER",
    "AOM_ENCODER",
    "DAV1D",
    "SvtEnc",
    "RAV1E",
    "OpenH264_DECODER",
  ].map((feature) => `-DWITH_${feature}=OFF`),
]);
run(cmake, ["--build", heifBuild, "--target", "heif"]);

const workerBuild = join(toolchain, "build", "worker");
configure(join(root, "native"), workerBuild, [
  `-DDEPS=${join(toolchain, "src")}`,
  `-DPREFIX=${prefix}`,
  `-DBUILT=${join(toolchain, "build")}`,
]);
run(cmake, ["--build", workerBuild]);

mkdirSync(join(root, "bin"), { recursive: true });
const worker = windows ? "image-worker.exe" : "image-worker";
copyFileSync(join(workerBuild, worker), join(root, "bin", worker));
console.log(`built bin/${worker}`);
