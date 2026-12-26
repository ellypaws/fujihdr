package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"fujihdr/pkg/library"
)

// Portable installs can keep FFmpeg beside the app without changing PATH.
func videoTool(name string) string {
	if exe, err := os.Executable(); err == nil {
		local := filepath.Join(filepath.Dir(exe), name)
		if runtime.GOOS == "windows" {
			local += ".exe"
		}
		if info, err := os.Stat(local); err == nil && info.Mode().IsRegular() {
			return local
		}
	}
	return name
}

func (a *asset) probeVideo(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, videoTool("ffprobe"), "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=codec_name,width,height,color_transfer:stream_side_data=rotation", "-of", "json", a.Source).Output()
	var info struct {
		Streams []struct {
			Width, Height int
			Codec         string                   `json:"codec_name"`
			Transfer      string                   `json:"color_transfer"`
			SideData      []struct{ Rotation int } `json:"side_data_list"`
		}
	}
	if err != nil || json.Unmarshal(data, &info) != nil || len(info.Streams) == 0 {
		slog.Warn("video metadata unavailable", "id", a.ID, "err", err)
		return
	}
	v := info.Streams[0]
	a.Width, a.Height, a.Codec, a.Transfer = v.Width, v.Height, v.Codec, v.Transfer
	for _, side := range v.SideData {
		if side.Rotation%180 != 0 {
			a.Width, a.Height = a.Height, a.Width
		}
	}
}

func (a *asset) poster(ctx context.Context, out string) error {
	filter := fmt.Sprintf("scale=%d:%d:force_original_aspect_ratio=decrease", thumbSide, thumbSide)
	if a.Transfer == "arib-std-b67" || a.Transfer == "smpte2084" {
		filter += ",zscale=t=linear:npl=100,format=gbrpf32le,zscale=p=bt709,tonemap=hable,zscale=t=bt709:m=bt709:r=full,format=yuvj420p"
	}
	tmp := out + ".partial.jpg"
	defer os.Remove(tmp)
	if err := exec.CommandContext(ctx, videoTool("ffmpeg"), "-nostdin", "-v", "error", "-y", "-threads", "2",
		"-i", a.Source, "-map", "0:v:0", "-frames:v", "1", "-vf", filter, "-q:v", "3", tmp).Run(); err != nil {
		return err
	}
	return os.Rename(tmp, out)
}

// videoExport is the file a movie was exported to.
type videoExport struct {
	// File is its path under the export folder, with forward slashes.
	File string `json:"file"`
	// Hash tells one version of the file from another.
	Hash string `json:"hash"`
	path string
}

// exported finds the file a movie was exported to, where the export folder and name pattern
// put it. The caller holds s.mu.
func (s *Server) exported(a *asset) *videoExport {
	if !a.Video {
		return nil
	}
	name := fileName(s.settings.Pattern, a) + ".MP4"
	full := filepath.Join(s.settings.Folder, filepath.FromSlash(name))
	info, err := os.Stat(full)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%d", name, info.Size(), info.ModTime().UnixNano()))
	return &videoExport{File: name, Hash: hex.EncodeToString(sum[:8]), path: full}
}

// exportedVideo serves the file a movie was exported to. It is already made for browsers, so
// only the VP9 version is prepared from it.
func (s *Server) exportedVideo(w http.ResponseWriter, r *http.Request) {
	a := s.find(r)
	var e *videoExport
	if a != nil {
		s.mu.Lock()
		e = s.exported(a)
		s.mu.Unlock()
	}
	if e == nil || e.Hash != r.PathValue("hash") {
		fail(w, http.StatusNotFound, "that export is gone")
		return
	}
	if r.URL.Query().Has("webm") {
		s.stream(w, r, a, e.path)
		return
	}
	if r.URL.Query().Has("download") {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(e.path)}))
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeFile(w, r, e.path)
}

func (s *Server) video(w http.ResponseWriter, r *http.Request) {
	a := s.find(r)
	if a == nil || !a.Video {
		fail(w, http.StatusNotFound, "no such video")
		return
	}
	s.stream(w, r, a, a.Source)
}

// stream serves the movie in src remuxed for browsers, or as VP9 for those without HEVC.
func (s *Server) stream(w http.ResponseWriter, r *http.Request, a *asset, src string) {
	webm := r.URL.Query().Has("webm")
	ffmpeg, err := exec.LookPath(videoTool("ffmpeg"))
	if err != nil {
		if webm {
			fail(w, http.StatusServiceUnavailable, "install FFmpeg to convert this movie")
			return
		}
		http.ServeFile(w, r, src)
		return
	}
	ext, kind := ".mp4", "video/mp4"
	if webm {
		ext, kind = ".vp9.webm", "video/webm"
	}
	rd := s.renderer
	key := sha256.Sum256([]byte(sourceKey(library.Asset{Source: src})))
	out := filepath.Join(rd.dir, a.ID, fmt.Sprintf("%x%s", key[:8], ext))
	if _, err := os.Stat(out); err != nil {
		_, err = rd.movies.do(r.Context(), out, func() (string, error) {
			release, ok := rd.take(rd.videoSlots)
			if !ok {
				return "", rd.ctx.Err()
			}
			defer release()
			if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
				return "", err
			}
			tmp := out + ".partial" + ext
			defer os.Remove(tmp)
			args := []string{"-nostdin", "-v", "error", "-y", "-i", src, "-map", "0:v:0", "-map", "0:a:0?", "-sn", "-dn"}
			if webm {
				// Preserve HDR transfer and bit depth for browsers without HEVC decoding.
				args = append(args, "-vf", "scale=w='min(1920,iw)':h='min(1920,ih)':force_original_aspect_ratio=decrease:force_divisible_by=2", "-c:v", "libvpx-vp9", "-row-mt", "1", "-threads", "6",
					"-deadline", "realtime", "-cpu-used", "5", "-crf", "22", "-b:v", "0", "-c:a", "libopus", "-b:a", "160k")
				if a.Transfer == "arib-std-b67" || a.Transfer == "smpte2084" {
					args = append(args, "-pix_fmt", "yuv420p10le", "-color_trc", a.Transfer)
				}
			} else {
				args = append(args, "-c:v", "copy", "-c:a", "aac", "-b:a", "256k", "-movflags", "+faststart", "-write_tmcd", "0")
				if a.Codec == "hevc" {
					args = append(args, "-tag:v", "hvc1")
				}
			}
			if err := exec.CommandContext(rd.ctx, ffmpeg, append(args, tmp)...).Run(); err != nil {
				return "", err
			}
			return out, os.Rename(tmp, out)
		})
		if err != nil {
			if r.Context().Err() == nil {
				slog.Warn("prepare video", "id", a.ID, "err", err)
				fail(w, http.StatusInternalServerError, "video preparation failed")
			}
			return
		}
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeFile(w, r, out)
}
