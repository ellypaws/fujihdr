// image-worker: the native half of the photo pipeline.
//
//   capabilities                      library versions
//   bin --raf F --out O [--bin N]     black-subtracted, white-balanced camera RGB averaged over
//                                     NxN photosites of the active area, plus the clipped
//                                     fraction of each block
//   develop --raf F --out O           demosaiced, white-balanced camera RGB of the active area,
//           [--passes N]              three little-endian uint16 per pixel
//   mux --base J --gainmap G --out O  camera JPEG plus gain map JPEG into one gain-map JPEG
//   preview --in J --out O            upright gain-map JPEG at gallery size
//   heif --in J --out O [--quality Q] a gain-map JPEG made by mux, as a gain-map HEIC
//   decode --in J --boost B --out O   independent decode at a display headroom, linear RGB,
//          [--shrink N]               averaged over NxN pixels
//
// bin and develop read the darkest frame of a file that holds several exposures.
//
// Float images are raw little-endian float32, interleaved, with dimensions in the JSON reply.
// Every command prints one JSON object on stdout. Diagnostics go to stderr.

#ifdef _WIN32
#include <winsock2.h>
#include <windows.h>
#include <shellapi.h>
#else
#include <arpa/inet.h>
#endif

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <map>
#include <string>
#include <vector>

#include <jpeglib.h>
#include <libheif/heif.h>
#include <libheif/heif_items.h>
#include <libheif/heif_properties.h>
#include <libraw/libraw.h>
#include "ultrahdr/gainmapmetadata.h"
#include "ultrahdr/icc.h"
#include "ultrahdr/ultrahdrcommon.h"
#include "ultrahdr_api.h"

namespace {

using Args = std::map<std::string, std::string>;

#ifdef _WIN32
std::wstring widen(const std::string& s) {
  int n = MultiByteToWideChar(CP_UTF8, 0, s.data(), (int)s.size(), nullptr, 0);
  std::wstring w(n, L'\0');
  MultiByteToWideChar(CP_UTF8, 0, s.data(), (int)s.size(), w.data(), n);
  return w;
}

std::string narrow(const wchar_t* w) {
  int n = WideCharToMultiByte(CP_UTF8, 0, w, -1, nullptr, 0, nullptr, nullptr);
  std::string s(n > 0 ? n - 1 : 0, '\0');
  WideCharToMultiByte(CP_UTF8, 0, w, -1, s.data(), n, nullptr, nullptr);
  return s;
}

FILE* openFile(const std::string& path, const char* mode) {
  return _wfopen(widen(path).c_str(), widen(mode).c_str());
}
const auto seekFile = _fseeki64;
const auto tellFile = _ftelli64;
#else
FILE* openFile(const std::string& path, const char* mode) {
  return fopen(path.c_str(), mode);
}
const auto seekFile = fseeko;
const auto tellFile = ftello;
#endif

bool readFile(const std::string& path, std::vector<uint8_t>& out) {
  FILE* f = openFile(path, "rb");
  if (!f) return false;
  seekFile(f, 0, SEEK_END);
  long long size = tellFile(f);
  seekFile(f, 0, SEEK_SET);
  out.resize((size_t)size);
  size_t got = fread(out.data(), 1, out.size(), f);
  fclose(f);
  return got == out.size();
}

uint32_t be32(const uint8_t* p) {
  return (uint32_t)p[0] << 24 | (uint32_t)p[1] << 16 | (uint32_t)p[2] << 8 | p[3];
}

bool readSpan(FILE* f, long long at, uint8_t* into, size_t size) {
  return seekFile(f, at, SEEK_SET) == 0 && fread(into, 1, size, f) == size;
}

// darkestFrame reads the frame with the least exposure from a RAW file the camera's HDR drive
// mode wrote, since that frame holds the most highlights. Such a file is one RAW file per
// exposure end to end, the first complete and the others without a preview, and LibRaw only
// reads the first. A later frame is returned behind the first one's header and preview, which
// makes it a complete file. Any other file leaves out empty.
bool darkestFrame(FILE* f, long long size, std::vector<uint8_t>& out) {
  // The frame list follows the file header: the frame count, then for each frame its start,
  // its length and a run of tags. Tag 0x2003 is the exposure against the first frame in stops.
  const size_t list = 148, records = 192;
  uint8_t head[1024];
  if (size < (long long)sizeof head || !readSpan(f, 0, head, sizeof head)) return true;
  if (memcmp(head + list, "FUJIFILMM-RAW", 13)) return true;
  const uint32_t frames = be32(head + list + 24), tags = be32(head + list + 40) & 0xffff;
  long long start = 0, length = 0;
  double least = 0;
  size_t at = records;
  for (uint32_t n = 0; n < frames; n++) {
    if (at + 16 > sizeof head || be32(head + at) || be32(head + at + 8)) return true;
    const long long frameStart = be32(head + at + 4), frameLength = be32(head + at + 12);
    at += 16;
    double stops = 0;
    for (uint32_t t = 0; t < tags; t++) {
      if (at + 4 > sizeof head) return true;
      const uint32_t id = head[at] << 8 | head[at + 1], bytes = head[at + 2] << 8 | head[at + 3];
      if (at + 4 + bytes > sizeof head) return true;
      if (id == 0x2003 && bytes == 4) {
        const int16_t num = (int16_t)(head[at + 4] << 8 | head[at + 5]);
        const int16_t den = (int16_t)(head[at + 6] << 8 | head[at + 7]);
        if (den) stops = (double)num / den;
      }
      at += 4 + bytes;
    }
    if (frameStart + frameLength > size || frameLength < 128) return true;
    if (n == 0 || stops < least) {
      least = stops;
      start = frameStart;
      length = frameLength;
    }
  }
  if (!length) return true;
  if (!start) {
    out.resize((size_t)length);
    return readSpan(f, 0, out.data(), out.size());
  }
  // Each frame's header names where its metadata and sensor data are: offset and length of
  // the one, then of the other.
  uint8_t own[128];
  if (!readSpan(f, start, own, sizeof own)) return false;
  const uint32_t lead = be32(head + 92), ownLead = be32(own + 92);
  const bool alike = be32(head + 96) == be32(own + 96) && be32(head + 104) == be32(own + 104) &&
                     be32(head + 100) - lead == be32(own + 100) - ownLead;
  if (!alike || ownLead >= length) return true;
  out.resize((size_t)lead + (size_t)(length - ownLead));
  return readSpan(f, 0, out.data(), lead) &&
         readSpan(f, start + ownLead, out.data() + lead, out.size() - lead);
}

bool readRaw(const std::string& path, std::vector<uint8_t>& out) {
  FILE* f = openFile(path, "rb");
  if (!f) return false;
  seekFile(f, 0, SEEK_END);
  const long long size = tellFile(f);
  bool ok = darkestFrame(f, size, out);
  if (ok && out.empty()) {
    out.resize((size_t)size);
    ok = readSpan(f, 0, out.data(), out.size());
  }
  fclose(f);
  return ok;
}

bool writeFile(const std::string& path, const void* data, size_t size) {
  FILE* f = openFile(path, "wb");
  if (!f) return false;
  size_t put = fwrite(data, 1, size, f);
  return fclose(f) == 0 && put == size;
}

int fail(const std::string& msg) {
  fprintf(stderr, "image-worker: %s\n", msg.c_str());
  return 1;
}

std::string need(const Args& a, const char* key) {
  auto it = a.find(key);
  if (it == a.end()) {
    fprintf(stderr, "image-worker: missing --%s\n", key);
    exit(2);
  }
  return it->second;
}

double number(const Args& a, const char* key, double fallback) {
  auto it = a.find(key);
  return it == a.end() ? fallback : atof(it->second.c_str());
}

std::string jsonString(const char* s) {
  std::string out = "\"";
  for (; *s; s++) {
    unsigned char c = (unsigned char)*s;
    if (c == '"' || c == '\\') {
      out += '\\';
      out += (char)c;
    } else if (c < 0x20) {
      char buf[8];
      snprintf(buf, sizeof buf, "\\u%04x", c);
      out += buf;
    } else {
      out += (char)c;
    }
  }
  return out + "\"";
}

int capabilities() {
  printf("{\"libraw\":%s,\"ultrahdr\":%s,\"heif\":%s}\n", jsonString(LibRaw::version()).c_str(),
         jsonString(UHDR_LIB_VERSION_STR).c_str(), jsonString(heif_get_version()).c_str());
  return 0;
}

int binRaw(const Args& a) {
  std::vector<uint8_t> file;
  if (!readRaw(need(a, "raf"), file)) return fail("cannot read raw file");
  int n = (int)number(a, "bin", 3);
  if (n < 1 || n > 24) return fail("bin must be 1..24");

  LibRaw raw;
  int rc = raw.open_buffer(file.data(), file.size());
  if (rc != LIBRAW_SUCCESS) return fail(std::string("open: ") + libraw_strerror(rc));
  rc = raw.unpack();
  if (rc != LIBRAW_SUCCESS) return fail(std::string("unpack: ") + libraw_strerror(rc));

  const auto& S = raw.imgdata.sizes;
  const auto& C = raw.imgdata.color;
  const auto& I = raw.imgdata.idata;
  const auto& O = raw.imgdata.other;
  const auto& F = raw.imgdata.makernotes.fuji;
  const ushort* mosaic = raw.imgdata.rawdata.raw_image;
  if (!mosaic) return fail("raw file has no single-channel mosaic");
  const int pitch = S.raw_pitch / 2;

  // Blocks cover the whole active area. The caller registers them against the camera JPEG,
  // whose frame is a lens-corrected crop of this area.
  const int cl = S.left_margin, ct = S.top_margin, cw = S.width, ch = S.height;
  const auto& crop = S.raw_inset_crops[0];

  const int ow = cw / n, oh = ch / n;
  const float white = (float)C.maximum;
  const unsigned clipLevel = (unsigned)number(a, "clip", C.maximum * 0.97);

  float wb[3];
  const float* mul = C.cam_mul[1] > 0 ? C.cam_mul : C.pre_mul;
  for (int c = 0; c < 3; c++) wb[c] = mul[c] / mul[1];

  float blackSum = 0;
  long long blackCount = 0;
  std::vector<float> out((size_t)ow * oh * 4);
  unsigned maxSeen = 0;
  long long clippedSites = 0;

  for (int y = 0; y < oh; y++) {
    for (int x = 0; x < ow; x++) {
      float sum[3] = {0, 0, 0};
      int count[3] = {0, 0, 0};
      int clipped = 0;
      for (int dy = 0; dy < n; dy++) {
        const int row = ct + y * n + dy;
        const int arow = row - S.top_margin;
        for (int dx = 0; dx < n; dx++) {
          const int col = cl + x * n + dx;
          const int acol = col - S.left_margin;
          int c = raw.COLOR(arow, acol);
          if (c == 3) c = 1;
          const unsigned v = mosaic[(size_t)row * pitch + col];
          float black = (float)C.black + (float)C.cblack[c];
          if (C.cblack[4] && C.cblack[5]) {
            black += (float)C.cblack[6 + (arow % C.cblack[4]) * C.cblack[5] + acol % C.cblack[5]];
          }
          blackSum += black;
          blackCount++;
          if (v > maxSeen) maxSeen = v;
          if (v >= clipLevel) clipped++;
          sum[c] += ((float)v - black) / (white - black);
          count[c]++;
        }
      }
      float* px = &out[((size_t)y * ow + x) * 4];
      for (int c = 0; c < 3; c++) px[c] = count[c] ? sum[c] / count[c] * wb[c] : 0;
      px[3] = (float)clipped / (float)(n * n);
      clippedSites += clipped;
    }
  }

  if (!writeFile(need(a, "out"), out.data(), out.size() * sizeof(float))) {
    return fail("cannot write output");
  }

  printf("{\"width\":%d,\"height\":%d,\"channels\":4,\"bin\":%d", ow, oh, n);
  printf(",\"insetLeft\":%d,\"insetTop\":%d,\"insetWidth\":%d,\"insetHeight\":%d", crop.cleft,
         crop.ctop, crop.cwidth, crop.cheight);
  printf(",\"rawWidth\":%d,\"rawHeight\":%d,\"leftMargin\":%d,\"topMargin\":%d,\"activeWidth\":%d,"
         "\"activeHeight\":%d,\"flip\":%d",
         S.raw_width, S.raw_height, S.left_margin, S.top_margin, S.width, S.height, S.flip);
  printf(",\"black\":%.3f,\"white\":%u,\"clipLevel\":%u,\"maxSeen\":%u,\"clippedFraction\":%.6f",
         blackCount ? blackSum / blackCount : 0.0, C.maximum, clipLevel, maxSeen,
         (double)clippedSites / ((double)ow * oh * n * n));
  printf(",\"wb\":[%.6f,%.6f,%.6f]", wb[0], wb[1], wb[2]);
  printf(",\"camToSRGB\":[");
  for (int r = 0; r < 3; r++) {
    for (int c = 0; c < 3; c++) printf("%s%.6f", r + c ? "," : "", C.rgb_cam[r][c]);
  }
  printf("]");
  printf(",\"make\":%s,\"model\":%s,\"xtrans\":%s", jsonString(I.make).c_str(),
         jsonString(I.model).c_str(), I.filters == 9 ? "true" : "false");
  printf(",\"iso\":%.1f,\"shutter\":%.8f,\"aperture\":%.2f,\"focalLength\":%.1f,\"timestamp\":%lld",
         O.iso_speed, O.shutter, O.aperture, O.focal_len, (long long)O.timestamp);
  printf(",\"lens\":%s", jsonString(raw.imgdata.lens.Lens).c_str());
  printf(",\"fuji\":{\"filmMode\":%u,\"dynamicRange\":%u,\"dynamicRangeSetting\":%u,"
         "\"developmentDynamicRange\":%u,\"autoDynamicRange\":%u,\"dRangePriority\":%u,"
         "\"expoMidPointShift\":%.4f,\"brightnessCompensation\":%.4f}",
         F.FilmMode, F.DynamicRange, F.DynamicRangeSetting, F.DevelopmentDynamicRange,
         F.AutoDynamicRange, F.DRangePriority, F.ExpoMidPointShift, F.BrightnessCompensation);
  printf("}\n");
  return 0;
}

int developRaw(const Args& a) {
  std::vector<uint8_t> file;
  if (!readRaw(need(a, "raf"), file)) return fail("cannot read raw file");

  LibRaw raw;
  auto& P = raw.imgdata.params;
  // Camera RGB with the camera's white balance and nothing else: no color matrix, tone curve,
  // brightening or rotation, and channels above white kept instead of clipped.
  P.output_color = 0;
  P.gamm[0] = P.gamm[1] = 1;
  P.no_auto_bright = 1;
  P.output_bps = 16;
  P.use_camera_wb = 1;
  P.highlight = 1;
  P.user_flip = 0;
  P.adjust_maximum_thr = 0;
  // Quality 3 runs the X-Trans demosaic with three passes, 2 with one.
  P.user_qual = number(a, "passes", 1) > 1 ? 3 : 2;

  int rc = raw.open_buffer(file.data(), file.size());
  if (rc != LIBRAW_SUCCESS) return fail(std::string("open: ") + libraw_strerror(rc));
  rc = raw.unpack();
  if (rc != LIBRAW_SUCCESS) return fail(std::string("unpack: ") + libraw_strerror(rc));
  rc = raw.dcraw_process();
  if (rc != LIBRAW_SUCCESS) return fail(std::string("process: ") + libraw_strerror(rc));

  const auto& S = raw.imgdata.sizes;
  const ushort (*image)[4] = raw.imgdata.image;
  if (!image) return fail("raw file was not developed");
  const size_t pixels = (size_t)S.iwidth * S.iheight;
  std::vector<uint16_t> out(pixels * 3);
  for (size_t i = 0; i < pixels; i++) {
    out[i * 3] = image[i][0];
    out[i * 3 + 1] = image[i][1];
    out[i * 3 + 2] = image[i][2];
  }
  if (!writeFile(need(a, "out"), out.data(), out.size() * sizeof(uint16_t))) {
    return fail("cannot write output");
  }
  // The largest white balance multiplier maps saturation to 65535, so green saturates lower.
  printf("{\"width\":%d,\"height\":%d,\"greenWhite\":%.3f}\n", S.iwidth, S.iheight,
         65535.0 * raw.imgdata.color.pre_mul[1]);
  return 0;
}

int check(uhdr_error_info_t e, const char* step) {
  if (e.error_code == UHDR_CODEC_OK) return 0;
  return fail(std::string(step) + ": " + (e.has_detail ? e.detail : "error"));
}

// leadMpf moves the index of the two images up beside the other application segments, and
// corrects the offset it holds, which counts from the index itself. The library writes it after
// the frame header, where Apple's readers do not look, so they showed the file without its
// gain map.
void leadMpf(std::vector<uint8_t>& jpeg) {
  size_t lead = 0, mpf = 0, mpfSize = 0;
  for (size_t i = 2; i + 4 <= jpeg.size() && jpeg[i] == 0xff;) {
    const uint8_t marker = jpeg[i + 1];
    const size_t size = 2 + ((size_t)jpeg[i + 2] << 8 | jpeg[i + 3]);
    if (marker == 0xda || i + size > jpeg.size()) break;
    const bool app = marker >= 0xe0 && marker <= 0xef;
    if (!app && !lead) lead = i;
    if (marker == 0xe2 && size >= 8 && !memcmp(&jpeg[i + 4], "MPF\0", 4)) {
      mpf = i;
      mpfSize = size;
      break;
    }
    i += size;
  }
  if (!mpf || !lead || mpf < lead) return;

  std::vector<uint8_t> segment(jpeg.begin() + mpf, jpeg.begin() + mpf + mpfSize);
  uint8_t* tiff = segment.data() + 8;
  const size_t room = segment.size() - 8;
  const bool big = tiff[0] == 'M';
  auto get = [&](size_t at, int bytes) {
    uint32_t v = 0;
    for (int k = 0; k < bytes; k++) v |= (uint32_t)tiff[at + k] << 8 * (big ? bytes - 1 - k : k);
    return v;
  };
  auto put = [&](size_t at, uint32_t v) {
    for (int k = 0; k < 4; k++) tiff[at + k] = (uint8_t)(v >> 8 * (big ? 3 - k : k));
  };
  if (room < 10) return;
  const size_t dir = get(4, 4);
  if (dir + 2 > room) return;
  const size_t count = get(dir, 2);
  for (size_t e = 0; e < count; e++) {
    const size_t entry = dir + 2 + e * 12;
    if (entry + 12 > room) return;
    if (get(entry, 2) != 0xb002) continue;
    // Each image has a 16 byte entry. The first image is at offset 0 by definition.
    const size_t images = get(entry + 4, 4) / 16, table = get(entry + 8, 4);
    for (size_t n = 1; n < images; n++) {
      const size_t offset = table + n * 16 + 8;
      if (offset + 4 > room) return;
      put(offset, get(offset, 4) + (uint32_t)(mpf - lead));
    }
  }
  jpeg.erase(jpeg.begin() + mpf, jpeg.begin() + mpf + mpfSize);
  jpeg.insert(jpeg.begin() + lead, segment.begin(), segment.end());
}

int writeGainMap(const Args& a, std::vector<uint8_t>& base, std::vector<uint8_t>& gain, uhdr_gainmap_metadata_t m);

int muxImage(const Args& a) {
  std::vector<uint8_t> base, gain;
  if (!readFile(need(a, "base"), base)) return fail("cannot read base jpeg");
  if (!readFile(need(a, "gainmap"), gain)) return fail("cannot read gain map jpeg");

  uhdr_gainmap_metadata_t m;
  for (int c = 0; c < 3; c++) {
    m.max_content_boost[c] = (float)number(a, "max-boost", 4);
    m.min_content_boost[c] = (float)number(a, "min-boost", 1);
    m.gamma[c] = (float)number(a, "gamma", 1);
    m.offset_sdr[c] = (float)number(a, "offset-sdr", 1.0 / 64);
    m.offset_hdr[c] = (float)number(a, "offset-hdr", 1.0 / 64);
  }
  m.hdr_capacity_min = (float)number(a, "capacity-min", 1);
  m.hdr_capacity_max = (float)number(a, "capacity-max", m.max_content_boost[0]);
  m.use_base_cg = 1;
  return writeGainMap(a, base, gain, m);
}

int writeGainMap(const Args& a, std::vector<uint8_t>& base, std::vector<uint8_t>& gain, uhdr_gainmap_metadata_t m) {
  // The camera JPEG is sRGB by EXIF tag alone. Declaring it makes the library embed an sRGB
  // ICC profile, which is what gain map readers go by.
  uhdr_compressed_image_t b{base.data(), base.size(), base.size(),
                            UHDR_CG_BT_709, UHDR_CT_SRGB, UHDR_CR_FULL_RANGE};
  uhdr_compressed_image_t g{gain.data(), gain.size(), gain.size(),
                            UHDR_CG_UNSPECIFIED, UHDR_CT_UNSPECIFIED, UHDR_CR_UNSPECIFIED};

  uhdr_codec_private_t* enc = uhdr_create_encoder();
  int rc = check(uhdr_enc_set_compressed_image(enc, &b, UHDR_BASE_IMG), "set base");
  if (!rc) rc = check(uhdr_enc_set_gainmap_image(enc, &g, &m), "set gain map");
  if (!rc) rc = check(uhdr_enc_set_output_format(enc, UHDR_CODEC_JPG), "set format");
  if (!rc) rc = check(uhdr_encode(enc), "encode");
  if (!rc) {
    uhdr_compressed_image_t* out = uhdr_get_encoded_stream(enc);
    if (!out) {
      rc = fail("no output");
    } else {
      std::vector<uint8_t> jpeg((uint8_t*)out->data, (uint8_t*)out->data + out->data_sz);
      leadMpf(jpeg);
      if (!writeFile(need(a, "out"), jpeg.data(), jpeg.size())) {
        rc = fail("cannot write output");
      } else {
        printf("{\"bytes\":%zu}\n", jpeg.size());
      }
    }
  }
  uhdr_release_encoder(enc);
  return rc;
}

// Plane is one 8-bit channel of an image.
struct Plane {
  int w = 0, h = 0;
  std::vector<uint8_t> px;
};

// decodeJpeg returns the planes of a JPEG as it stores them: luma alone, or luma and both
// chroma at full size. libjpeg ends the process with a message when the data is bad.
std::vector<Plane> decodeJpeg(const void* data, size_t size, bool gray, int divisor = 1) {
  jpeg_decompress_struct d;
  jpeg_error_mgr err;
  d.err = jpeg_std_error(&err);
  jpeg_create_decompress(&d);
  jpeg_mem_src(&d, (const unsigned char*)data, (unsigned long)size);
  jpeg_read_header(&d, TRUE);
  d.scale_num = 1;
  d.scale_denom = divisor;
  d.out_color_space = gray ? JCS_GRAYSCALE : JCS_YCbCr;
  jpeg_start_decompress(&d);
  const int w = (int)d.output_width, h = (int)d.output_height, n = d.output_components;
  std::vector<Plane> planes(n);
  for (auto& p : planes) {
    p.w = w;
    p.h = h;
    p.px.resize((size_t)w * h);
  }
  std::vector<uint8_t> row((size_t)w * n);
  for (int y = 0; y < h; y++) {
    JSAMPROW rows[1] = {row.data()};
    jpeg_read_scanlines(&d, rows, 1);
    for (int c = 0; c < n; c++) {
      uint8_t* out = planes[c].px.data() + (size_t)y * w;
      for (int x = 0; x < w; x++) out[x] = row[(size_t)x * n + c];
    }
  }
  jpeg_finish_decompress(&d);
  jpeg_destroy_decompress(&d);
  return planes;
}

// halve averages each 2x2 block, which is how 4:2:0 chroma is made.
Plane halve(const Plane& in) {
  Plane out;
  out.w = (in.w + 1) / 2;
  out.h = (in.h + 1) / 2;
  out.px.resize((size_t)out.w * out.h);
  for (int y = 0; y < out.h; y++) {
    const uint8_t* a = in.px.data() + (size_t)(2 * y) * in.w;
    const uint8_t* b = in.px.data() + (size_t)std::min(2 * y + 1, in.h - 1) * in.w;
    for (int x = 0; x < out.w; x++) {
      const int x0 = 2 * x, x1 = std::min(2 * x + 1, in.w - 1);
      out.px[(size_t)y * out.w + x] = (uint8_t)((a[x0] + a[x1] + b[x0] + b[x1] + 2) / 4);
    }
  }
  return out;
}

// upright turns a plane the way its EXIF orientation asks, for the three rotations cameras write.
Plane upright(const Plane& in, int orientation) {
  if (orientation != 3 && orientation != 6 && orientation != 8) return in;
  Plane out;
  const bool quarter = orientation != 3;
  out.w = quarter ? in.h : in.w;
  out.h = quarter ? in.w : in.h;
  out.px.resize(in.px.size());
  for (int y = 0; y < out.h; y++) {
    for (int x = 0; x < out.w; x++) {
      int sx, sy;
      if (orientation == 3) {
        sx = in.w - 1 - x;
        sy = in.h - 1 - y;
      } else if (orientation == 6) {
        sx = y;
        sy = in.h - 1 - x;
      } else {
        sx = in.w - 1 - y;
        sy = x;
      }
      out.px[(size_t)y * out.w + x] = in.px[(size_t)sy * in.w + sx];
    }
  }
  return out;
}

// takeOrientation returns the orientation an EXIF block records and resets it to upright.
int takeOrientation(uint8_t* tiff, size_t size) {
  if (size < 8) return 1;
  const bool big = tiff[0] == 'M';
  auto get = [&](size_t at, int bytes) {
    uint32_t v = 0;
    for (int k = 0; k < bytes; k++) v |= (uint32_t)tiff[at + k] << 8 * (big ? bytes - 1 - k : k);
    return v;
  };
  const size_t dir = get(4, 4);
  if (dir + 2 > size) return 1;
  const size_t count = get(dir, 2);
  for (size_t e = 0; e < count; e++) {
    const size_t entry = dir + 2 + e * 12;
    if (entry + 12 > size) break;
    if (get(entry, 2) != 0x0112) continue;
    const int orientation = (int)get(entry + 8, 2);
    tiff[entry + 8] = big ? 0 : 1;
    tiff[entry + 9] = big ? 1 : 0;
    return orientation;
  }
  return 1;
}

int heifCheck(heif_error e, const char* step) {
  if (e.code == heif_error_Ok) return 0;
  return fail(std::string(step) + ": " + (e.message ? e.message : "error"));
}

heif_image* heifImage(const std::vector<Plane>& planes) {
  const bool colour = planes.size() == 3;
  heif_image* img = nullptr;
  if (heif_image_create(planes[0].w, planes[0].h, colour ? heif_colorspace_YCbCr : heif_colorspace_monochrome,
                        colour ? heif_chroma_420 : heif_chroma_monochrome, &img).code != heif_error_Ok) {
    return nullptr;
  }
  const heif_channel channels[3] = {heif_channel_Y, heif_channel_Cb, heif_channel_Cr};
  for (size_t c = 0; c < planes.size(); c++) {
    const Plane& p = planes[c];
    if (heif_image_add_plane(img, channels[c], p.w, p.h, 8).code != heif_error_Ok) {
      heif_image_release(img);
      return nullptr;
    }
    int stride = 0;
    uint8_t* dst = heif_image_get_plane(img, channels[c], &stride);
    for (int y = 0; y < p.h; y++) memcpy(dst + (size_t)y * stride, p.px.data() + (size_t)y * p.w, p.w);
  }
  return img;
}

// A HEIC stores its picture in tiles of this size, as phones do, so that no reader has to
// decode a whole photograph in one piece.
const int kTileSide = 512;
// kThumbSide is the long side of the small copy that file lists show without reading the tiles.
const int kThumbSide = 480;

// tile cuts one grid tile out of an image's planes. Past the image's edge it repeats the last
// row and column, and the grid crops those away again.
std::vector<Plane> tile(const std::vector<Plane>& planes, int tx, int ty) {
  std::vector<Plane> out(planes.size());
  for (size_t c = 0; c < planes.size(); c++) {
    const Plane& in = planes[c];
    const int side = c == 0 ? kTileSide : kTileSide / 2;
    const int x0 = tx * side, kept = std::min(in.w - x0, side);
    Plane& p = out[c];
    p.w = p.h = side;
    p.px.resize((size_t)side * side);
    for (int y = 0; y < side; y++) {
      const uint8_t* row = in.px.data() + (size_t)std::min(ty * side + y, in.h - 1) * in.w;
      uint8_t* dst = p.px.data() + (size_t)y * side;
      memcpy(dst, row + x0, kept);
      memset(dst + kept, row[in.w - 1], side - kept);
    }
  }
  return out;
}

// shrink averages a plane down to w by h.
Plane shrink(const Plane& in, int w, int h) {
  Plane out;
  out.w = w;
  out.h = h;
  out.px.resize((size_t)w * h);
  for (int y = 0; y < h; y++) {
    const int y0 = (int)((int64_t)y * in.h / h), y1 = std::max((int)((int64_t)(y + 1) * in.h / h), y0 + 1);
    for (int x = 0; x < w; x++) {
      const int x0 = (int)((int64_t)x * in.w / w), x1 = std::max((int)((int64_t)(x + 1) * in.w / w), x0 + 1);
      uint32_t sum = 0;
      for (int sy = y0; sy < y1; sy++) {
        const uint8_t* row = in.px.data() + (size_t)sy * in.w;
        for (int sx = x0; sx < x1; sx++) sum += row[sx];
      }
      const uint32_t count = (uint32_t)(y1 - y0) * (uint32_t)(x1 - x0);
      out.px[(size_t)y * w + x] = (uint8_t)((sum + count / 2) / count);
    }
  }
  return out;
}

heif_error collect(heif_context*, const void* data, size_t size, void* userdata) {
  auto* out = (std::vector<uint8_t>*)userdata;
  out->insert(out->end(), (const uint8_t*)data, (const uint8_t*)data + size);
  return {heif_error_Ok, heif_suberror_Unspecified, nullptr};
}

// heifFromJpeg rewrites a gain-map JPEG as a gain-map HEIC: the same base rendition, gain map
// and ISO 21496-1 metadata, with HEVC in place of JPEG compression. The base rendition is a
// grid of tiles with a thumbnail, as in a phone's HEIC. The pixels are stored upright, because
// readers differ on whether a gain map follows its base image's rotation.
int heifFromJpeg(const Args& a) {
  std::vector<uint8_t> file;
  if (!readFile(need(a, "in"), file)) return fail("cannot read input");
  if (!is_uhdr_image(file.data(), (int)file.size())) return fail("not a gain-map image");
  const int quality = (int)number(a, "quality", 90);

  uhdr_compressed_image_t in{file.data(), file.size(), file.size(),
                             UHDR_CG_UNSPECIFIED, UHDR_CT_UNSPECIFIED, UHDR_CR_UNSPECIFIED};
  uhdr_codec_private_t* dec = uhdr_create_decoder();
  int rc = check(uhdr_dec_set_image(dec, &in), "set image");
  if (!rc) rc = check(uhdr_dec_probe(dec), "probe");
  uhdr_mem_block_t* baseJpeg = rc ? nullptr : uhdr_dec_get_base_image(dec);
  uhdr_mem_block_t* gainJpeg = rc ? nullptr : uhdr_dec_get_gainmap_image(dec);
  uhdr_gainmap_metadata_t* meta = rc ? nullptr : uhdr_dec_get_gainmap_metadata(dec);
  if (!rc && (!baseJpeg || !gainJpeg || !meta)) rc = fail("the input has no gain map");
  if (rc) {
    uhdr_release_decoder(dec);
    return rc;
  }

  std::vector<uint8_t> exif;
  if (uhdr_mem_block_t* block = uhdr_dec_get_exif(dec)) {
    const uint8_t* p = (const uint8_t*)block->data;
    size_t n = block->data_sz;
    if (n > 6 && !memcmp(p, "Exif\0\0", 6)) {
      p += 6;
      n -= 6;
    }
    exif.assign(p, p + n);
  }
  const int orientation = takeOrientation(exif.data(), exif.size());

  std::vector<Plane> full = decodeJpeg(baseJpeg->data, baseJpeg->data_sz, false);
  if (full.size() != 3) {
    uhdr_release_decoder(dec);
    return fail("the base image is not a colour JPEG");
  }
  std::vector<Plane> base = {upright(full[0], orientation), upright(halve(full[1]), orientation),
                             upright(halve(full[2]), orientation)};
  full.clear();
  std::vector<Plane> gain = {upright(decodeJpeg(gainJpeg->data, gainJpeg->data_sz, true)[0], orientation)};

  ultrahdr::uhdr_gainmap_metadata_ext_t ext(*meta, ultrahdr::kJpegrVersion);
  ultrahdr::uhdr_gainmap_metadata_frac frac;
  std::vector<uint8_t> iso;
  rc = check(ultrahdr::uhdr_gainmap_metadata_frac::gainmapMetadataFloatToFraction(&ext, &frac), "metadata");
  if (!rc) rc = check(ultrahdr::uhdr_gainmap_metadata_frac::encodeGainmapMetadata(&frac, iso), "metadata");
  const float headroom = meta->max_content_boost[0];
  uhdr_release_decoder(dec);
  if (rc) return rc;

  const int width = base[0].w, height = base[0].h;
  heif_context* ctx = heif_context_alloc();
  heif_encoder* encoder = nullptr;
  heif_encoding_options* options = heif_encoding_options_alloc();
  heif_color_profile_nclx* nclx = heif_nclx_color_profile_alloc();
  heif_image* gainImage = heifImage(gain);
  heif_image_handle* baseHandle = nullptr;
  heif_image_handle* thumbHandle = nullptr;
  heif_image_handle* gainHandle = nullptr;
  std::vector<uint8_t> out;
  if (!ctx || !options || !nclx || !gainImage) rc = fail("out of memory");

  if (!rc) rc = heifCheck(heif_context_get_encoder_for_format(ctx, heif_compression_HEVC, &encoder), "encoder");
  if (!rc) rc = heifCheck(heif_encoder_set_lossy_quality(encoder, quality), "quality");
  std::shared_ptr<ultrahdr::DataStruct> icc;
  const uint8_t* profile = nullptr;
  size_t profileSize = 0;
  if (!rc) {
    // JPEG stores full-range BT.601 YCbCr, and the planes go into HEVC unconverted.
    nclx->color_primaries = heif_color_primaries_ITU_R_BT_709_5;
    nclx->transfer_characteristics = heif_transfer_characteristic_IEC_61966_2_1;
    nclx->matrix_coefficients = heif_matrix_coefficients_ITU_R_BT_601_6;
    nclx->full_range_flag = 1;
    options->save_two_colr_boxes_when_ICC_and_nclx_available = 1;
    options->output_nclx_profile = nclx;
    icc = ultrahdr::IccHelper::writeIccProfile(UHDR_CT_SRGB, UHDR_CG_BT_709);
    profile = (uint8_t*)icc->getData() + ultrahdr::kICCIdentifierSize;
    profileSize = icc->getLength() - ultrahdr::kICCIdentifierSize;
  }
  // encode adds one picture of the base rendition, a tile or the thumbnail, with its colour.
  auto encode = [&](const std::vector<Plane>& planes, int tx, int ty) {
    heif_image* img = heifImage(planes);
    if (!img) return fail("out of memory");
    int err = heifCheck(heif_image_set_raw_color_profile(img, "prof", profile, profileSize), "profile");
    if (!err) err = heifCheck(heif_image_set_nclx_color_profile(img, nclx), "base colour");
    if (!err && tx < 0) err = heifCheck(heif_context_encode_image(ctx, img, encoder, options, &thumbHandle), "encode thumbnail");
    if (!err && tx >= 0) err = heifCheck(heif_context_add_image_tile(ctx, baseHandle, tx, ty, img, encoder), "encode tile");
    heif_image_release(img);
    return err;
  };
  const int columns = (width + kTileSide - 1) / kTileSide, rows = (height + kTileSide - 1) / kTileSide;
  if (!rc) rc = heifCheck(heif_context_add_grid_image(ctx, width, height, columns, rows, options, &baseHandle), "grid");
  for (int ty = 0; !rc && ty < rows; ty++) {
    for (int tx = 0; !rc && tx < columns; tx++) rc = encode(tile(base, tx, ty), tx, ty);
  }
  const heif_item_id baseId = rc ? 0 : heif_image_handle_get_item_id(baseHandle);
  if (!rc) {
    // The grid says the same about its colour as its tiles do.
    std::vector<uint8_t> prof = {'p', 'r', 'o', 'f'};
    prof.insert(prof.end(), profile, profile + profileSize);
    const uint8_t described[] = {'n', 'c', 'l', 'x', 0, (uint8_t)nclx->color_primaries, 0,
                                 (uint8_t)nclx->transfer_characteristics, 0, (uint8_t)nclx->matrix_coefficients, 0x80};
    const uint32_t colr = heif_fourcc('c', 'o', 'l', 'r');
    rc = heifCheck(heif_item_add_raw_property(ctx, baseId, colr, nullptr, prof.data(), prof.size(), 0, nullptr), "grid profile");
    if (!rc) rc = heifCheck(heif_item_add_raw_property(ctx, baseId, colr, nullptr, described, sizeof described, 0, nullptr), "grid colour");
  }
  if (!rc && !exif.empty()) {
    rc = heifCheck(heif_context_add_exif_metadata(ctx, baseHandle, exif.data(), (int)exif.size()), "exif");
  }
  const double scale = (double)kThumbSide / std::max(width, height);
  if (!rc && scale < 1) {
    const int w = std::max((int)lround(width * scale) & ~1, 2), h = std::max((int)lround(height * scale) & ~1, 2);
    rc = encode({shrink(base[0], w, h), shrink(base[1], w / 2, h / 2), shrink(base[2], w / 2, h / 2)}, -1, -1);
    // libheif's own call for this writes the link backwards.
    if (!rc) {
      rc = heifCheck(heif_context_add_item_reference(ctx, heif_fourcc('t', 'h', 'm', 'b'),
                                                     heif_image_handle_get_item_id(thumbHandle), baseId),
                     "thumbnail");
    }
  }
  if (!rc) rc = heifCheck(heif_context_set_primary_image(ctx, baseHandle), "primary image");
  if (!rc) {
    // A gain map is numbers, not colour, so its primaries and transfer stay unspecified.
    nclx->color_primaries = heif_color_primaries_unspecified;
    nclx->transfer_characteristics = heif_transfer_characteristic_unspecified;
    rc = heifCheck(heif_image_set_nclx_color_profile(gainImage, nclx), "gain map colour");
  }
  if (!rc) rc = heifCheck(heif_encoder_set_lossy_quality(encoder, std::max(quality, 90)), "quality");
  if (!rc) {
    heif_color_profile_nclx* hdr = heif_nclx_color_profile_alloc();
    // The HDR rendition keeps the base image's primaries. PQ marks it as HDR for readers that
    // go by the colour description.
    hdr->color_primaries = heif_color_primaries_ITU_R_BT_709_5;
    hdr->transfer_characteristics = heif_transfer_characteristic_ITU_R_BT_2100_0_PQ;
    hdr->matrix_coefficients = heif_matrix_coefficients_ITU_R_BT_601_6;
    hdr->full_range_flag = 1;
    rc = heifCheck(heif_context_encode_gain_map_image(ctx, baseHandle, encoder, gainImage, options, iso.data(),
                                                      (int)iso.size(), hdr, &gainHandle),
                   "encode gain map");
    heif_nclx_color_profile_free(hdr);
  }
  if (!rc) {
    // Apple's readers from before the ISO gain map look for the map as an auxiliary image of
    // this type, with the headroom beside it. They apply it by their own curve, which comes
    // close to the ISO one.
    const heif_item_id gainId = heif_image_handle_get_item_id(gainHandle);
    static const char kind[] = "urn:com:apple:photo:2020:aux:hdrgainmap";
    std::vector<uint8_t> aux(4, 0);
    aux.insert(aux.end(), kind, kind + sizeof kind);
    char xmp[512];
    const int xmpSize = snprintf(xmp, sizeof xmp,
                                 "<x:xmpmeta xmlns:x=\"adobe:ns:meta/\">"
                                 "<rdf:RDF xmlns:rdf=\"http://www.w3.org/1999/02/22-rdf-syntax-ns#\">"
                                 "<rdf:Description rdf:about=\"\" xmlns:HDRGainMap=\"http://ns.apple.com/HDRGainMap/1.0/\">"
                                 "<HDRGainMap:HDRGainMapVersion>131072</HDRGainMap:HDRGainMapVersion>"
                                 "<HDRGainMap:HDRGainMapHeadroom>%.6f</HDRGainMap:HDRGainMapHeadroom>"
                                 "</rdf:Description></rdf:RDF></x:xmpmeta>",
                                 headroom);
    rc = heifCheck(heif_item_add_raw_property(ctx, gainId, heif_fourcc('a', 'u', 'x', 'C'), nullptr, aux.data(),
                                              aux.size(), 1, nullptr),
                   "gain map type");
    if (!rc) rc = heifCheck(heif_context_add_item_reference(ctx, heif_fourcc('a', 'u', 'x', 'l'), gainId, baseId), "gain map link");
    if (!rc) rc = heifCheck(heif_context_add_XMP_metadata(ctx, gainHandle, xmp, xmpSize), "gain map headroom");
  }
  if (!rc) {
    heif_writer writer{1, collect};
    rc = heifCheck(heif_context_write(ctx, &writer, &out), "write");
  }
  if (!rc && !writeFile(need(a, "out"), out.data(), out.size())) rc = fail("cannot write output");
  if (!rc) printf("{\"bytes\":%zu,\"width\":%d,\"height\":%d}\n", out.size(), width, height);

  if (gainHandle) heif_image_handle_release(gainHandle);
  if (thumbHandle) heif_image_handle_release(thumbHandle);
  if (baseHandle) heif_image_handle_release(baseHandle);
  if (gainImage) heif_image_release(gainImage);
  if (nclx) heif_nclx_color_profile_free(nclx);
  if (options) heif_encoding_options_free(options);
  if (encoder) heif_encoder_release(encoder);
  if (ctx) heif_context_free(ctx);
  return rc;
}

float halfToFloat(uint16_t h) {
  const uint32_t sign = (uint32_t)(h & 0x8000) << 16;
  uint32_t exp = (h >> 10) & 0x1f;
  uint32_t man = h & 0x3ff;
  uint32_t bits;
  if (exp == 0) {
    if (man == 0) {
      bits = sign;
    } else {
      exp = 1;
      while (!(man & 0x400)) {
        man <<= 1;
        exp--;
      }
      man &= 0x3ff;
      bits = sign | ((exp + 112) << 23) | (man << 13);
    }
  } else if (exp == 31) {
    bits = sign | 0x7f800000 | (man << 13);
  } else {
    bits = sign | ((exp + 112) << 23) | (man << 13);
  }
  float f;
  memcpy(&f, &bits, sizeof f);
  return f;
}

std::vector<uint8_t> previewJpeg(const uhdr_mem_block_t& input, bool gray, int orientation, int divisor) {
  auto planes = decodeJpeg(input.data, input.data_sz, gray, divisor);
  if (orientation != 1) {
    for (auto& plane : planes) plane = upright(plane, orientation);
  }
  jpeg_compress_struct c{};
  jpeg_error_mgr err;
  c.err = jpeg_std_error(&err);
  jpeg_create_compress(&c);
  unsigned char* data = nullptr;
  unsigned long size = 0;
  jpeg_mem_dest(&c, &data, &size);
  c.image_width = planes[0].w;
  c.image_height = planes[0].h;
  c.input_components = gray ? 1 : 3;
  c.in_color_space = gray ? JCS_GRAYSCALE : JCS_YCbCr;
  jpeg_set_defaults(&c);
  jpeg_set_quality(&c, gray ? 95 : 88, TRUE);
  jpeg_start_compress(&c, TRUE);
  std::vector<uint8_t> row(c.image_width * c.input_components);
  while (c.next_scanline < c.image_height) {
    for (unsigned x = 0; x < c.image_width; x++) {
      for (int k = 0; k < c.input_components; k++) {
        row[x*c.input_components+k] = planes[k].px[c.next_scanline*c.image_width+x];
      }
    }
    JSAMPROW line = row.data();
    jpeg_write_scanlines(&c, &line, 1);
  }
  jpeg_finish_compress(&c);
  jpeg_destroy_compress(&c);
  std::vector<uint8_t> result(data, data + size);
  std::free(data);
  return result;
}

int preview(const Args& a, uhdr_codec_private_t* dec) {
  auto* base = uhdr_dec_get_base_image(dec);
  auto* gain = uhdr_dec_get_gainmap_image(dec);
  auto* meta = uhdr_dec_get_gainmap_metadata(dec);
  if (!base || !gain || !meta) return fail("missing gain map");
  int orientation = 1;
  if (auto* exif = uhdr_dec_get_exif(dec)) {
    auto* p = (uint8_t*)exif->data;
    size_t n = exif->data_sz;
    if (n >= 6 && !memcmp(p, "Exif\0\0", 6)) {
      p += 6;
      n -= 6;
    }
    std::vector<uint8_t> tiff(p, p+n);
    orientation = takeOrientation(tiff.data(), tiff.size());
  }
  const int side = std::max(uhdr_dec_get_image_width(dec), uhdr_dec_get_image_height(dec));
  int divisor = 1;
  while (divisor < 8 && side > 1024 * divisor) divisor *= 2;
  auto small = previewJpeg(*base, false, orientation, divisor);
  auto map = previewJpeg(*gain, true, orientation, std::max(1, divisor/2));
  return writeGainMap(a, small, map, *meta);
}

int decodeImage(const Args& a, bool gallery = false) {
  std::vector<uint8_t> file;
  if (!readFile(need(a, "in"), file)) return fail("cannot read input");
  if (!is_uhdr_image(file.data(), (int)file.size())) return fail("not a gain-map image");

  uhdr_compressed_image_t in{file.data(), file.size(), file.size(),
                             UHDR_CG_UNSPECIFIED, UHDR_CT_UNSPECIFIED, UHDR_CR_UNSPECIFIED};
  uhdr_codec_private_t* dec = uhdr_create_decoder();
  int rc = check(uhdr_dec_set_image(dec, &in), "set image");
  if (!rc) rc = check(uhdr_dec_set_out_img_format(dec, UHDR_IMG_FMT_64bppRGBAHalfFloat), "format");
  if (!rc) rc = check(uhdr_dec_set_out_color_transfer(dec, UHDR_CT_LINEAR), "transfer");
  if (!rc) {
    rc = check(uhdr_dec_set_out_max_display_boost(dec, (float)number(a, "boost", 4)), "boost");
  }
  if (!rc) rc = check(uhdr_dec_probe(dec), "probe");
  if (!rc && gallery) {
    rc = preview(a, dec);
    uhdr_release_decoder(dec);
    return rc;
  }
  if (!rc && a.count("base-out")) {
    uhdr_mem_block_t* base = uhdr_dec_get_base_image(dec);
    if (!base || !writeFile(a.at("base-out"), base->data, base->data_sz)) {
      rc = fail("cannot write base image");
    }
  }
  if (!rc && a.count("out")) {
    rc = check(uhdr_decode(dec), "decode");
    if (!rc) {
      uhdr_raw_image_t* img = uhdr_get_decoded_image(dec);
      const int n = (int)number(a, "shrink", 1);
      const unsigned ow = img->w / n, oh = img->h / n;
      std::vector<float> rgb((size_t)ow * oh * 3);
      const uint16_t* src = (const uint16_t*)img->planes[UHDR_PLANE_PACKED];
      const size_t stride = (size_t)img->stride[UHDR_PLANE_PACKED] * 4;
      for (unsigned y = 0; y < oh; y++) {
        for (unsigned x = 0; x < ow; x++) {
          float sum[3] = {0, 0, 0};
          for (int dy = 0; dy < n; dy++) {
            const uint16_t* row = src + (size_t)(y * n + dy) * stride + (size_t)x * n * 4;
            for (int dx = 0; dx < n; dx++) {
              for (int c = 0; c < 3; c++) sum[c] += halfToFloat(row[dx * 4 + c]);
            }
          }
          for (int c = 0; c < 3; c++) rgb[((size_t)y * ow + x) * 3 + c] = sum[c] / (float)(n * n);
        }
      }
      if (!writeFile(a.at("out"), rgb.data(), rgb.size() * sizeof(float))) {
        rc = fail("cannot write output");
      }
    }
  }
  if (!rc) {
    uhdr_gainmap_metadata_t* m = uhdr_dec_get_gainmap_metadata(dec);
    uhdr_mem_block_t* icc = uhdr_dec_get_icc(dec);
    uhdr_mem_block_t* exif = uhdr_dec_get_exif(dec);
    printf("{\"width\":%d,\"height\":%d,\"gainMapWidth\":%d,\"gainMapHeight\":%d",
           uhdr_dec_get_image_width(dec), uhdr_dec_get_image_height(dec),
           uhdr_dec_get_gainmap_width(dec), uhdr_dec_get_gainmap_height(dec));
    printf(",\"maxBoost\":%.6f,\"minBoost\":%.6f,\"gamma\":%.6f,\"offsetSDR\":%.6f,"
           "\"offsetHDR\":%.6f,\"capacityMin\":%.6f,\"capacityMax\":%.6f,\"useBaseGamut\":%d",
           m->max_content_boost[0], m->min_content_boost[0], m->gamma[0], m->offset_sdr[0],
           m->offset_hdr[0], m->hdr_capacity_min, m->hdr_capacity_max, m->use_base_cg);
    printf(",\"iccBytes\":%zu,\"exifBytes\":%zu}\n", icc ? icc->data_sz : 0,
           exif ? exif->data_sz : 0);
  }
  uhdr_release_decoder(dec);
  return rc;
}

}  // namespace

#ifdef _WIN32
int main() {
  int argc = 0;
  wchar_t** wargv = CommandLineToArgvW(GetCommandLineW(), &argc);
  if (!wargv) return fail("cannot read command line");
  auto arg = [&](int i) { return narrow(wargv[i]); };
#else
int main(int argc, char** argv) {
  auto arg = [&](int i) { return std::string(argv[i]); };
#endif
  if (argc < 2) return fail("usage: image-worker <capabilities|bin|develop|mux|heif|decode|preview> [--key value]...");
  const std::string command = arg(1);
  Args args;
  for (int i = 2; i + 1 < argc; i += 2) {
    std::string key = arg(i);
    if (key.rfind("--", 0) != 0) return fail("expected --key, got " + key);
    args[key.substr(2)] = arg(i + 1);
  }

  if (command == "capabilities") return capabilities();
  if (command == "bin") return binRaw(args);
  if (command == "develop") return developRaw(args);
  if (command == "mux") return muxImage(args);
  if (command == "heif") return heifFromJpeg(args);
  if (command == "decode") return decodeImage(args);
  if (command == "preview") return decodeImage(args, true);
  return fail("unknown command " + command);
}
