package server

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"fujihdr/scripts"
)

type subjectProgress struct {
	Phase   string `json:"phase"`
	Done    int    `json:"done"`
	Skipped int    `json:"skipped"`
	Total   int    `json:"total"`
	Error   string `json:"error,omitempty"`
}

type subjectPhoto struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

// The worker checks between batches so a pause keeps completed tags.
func (s *Server) subjectActive(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	active := onComputer(r) && s.subjectRun == r.PathValue("run") && s.subjectProgress.Phase != "pausing"
	s.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	reply(w, active)
}

func (s *Server) startSubjects(w http.ResponseWriter, r *http.Request) {
	if !onComputer(r) {
		fail(w, http.StatusForbidden, "Start photo tagging on the computer running FujiHDR.")
		return
	}
	// Cross-site requests must pass this check even with Insecure enabled.
	if origin := r.Header.Get("Origin"); origin != "" && !strings.EqualFold(origin, requestOrigin(r)) {
		fail(w, http.StatusForbidden, "Open FujiHDR on this computer to start tagging.")
		return
	}
	if _, _, ok := subjectRuntimeArchive(); !ok {
		fail(w, http.StatusBadRequest, "Photo tagging is unavailable on this version of FujiHDR.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method == http.MethodDelete {
		if s.subjectRun != "" {
			s.subjectProgress.Phase = "pausing"
			s.hub.broadcast(message{Type: "subjects", Subjects: &s.subjectProgress})
		}
		reply(w, s.subjectProgress)
		return
	}
	if s.subjectRun != "" {
		reply(w, s.subjectProgress)
		return
	}
	var photos []subjectPhoto
	for _, a := range s.assets {
		if !a.Video && a.Subjects == nil {
			photos = append(photos, subjectPhoto{ID: a.ID, Version: a.Version})
		}
	}
	if len(photos) == 0 {
		reply(w, subjectProgress{Phase: "done"})
		return
	}
	s.subjectProgress = subjectProgress{Phase: "setup", Total: len(photos)}
	s.hub.broadcast(message{Type: "subjects", Subjects: &s.subjectProgress})
	s.subjectRun = secret(12)
	go s.runSubjects(s.subjectRun, photos)
	reply(w, s.subjectProgress)
}

func (s *Server) runSubjects(run string, photos []subjectPhoto) {
	progress := subjectProgress{Phase: "setup", Total: len(photos)}
	publish := func(finished bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.subjectProgress.Phase == "pausing" && !finished {
			return
		}
		if finished {
			s.subjectRun = ""
		}
		s.subjectProgress = progress
		s.hub.broadcast(message{Type: "subjects", Subjects: &s.subjectProgress})
	}
	err := s.indexSubjects(run, photos, func(update subjectProgress) {
		update.Total = len(photos)
		progress = update
		publish(false)
	})
	s.sync()
	switch {
	case progress.Phase == "paused":
	case err != nil:
		slog.Warn("photo tagging", "phase", progress.Phase, "err", err)
		switch progress.Phase {
		case "setup":
			progress.Error = "Could not set up photo tagging. Check your internet connection and try again."
		case "download":
			progress.Error = "Could not download the detector. Check your internet connection and try again."
		default:
			progress.Error = "Photo tagging stopped. Try again to continue from the photos already checked."
		}
		progress.Phase = "error"
	case progress.Skipped > 0:
		progress.Phase = "error"
		progress.Error = "Some photos could not be opened. Check that their folders are connected and try again."
	default:
		progress.Phase = "done"
	}
	publish(true)
}

func (s *Server) indexSubjects(run string, photos []subjectPhoto, update func(subjectProgress)) error {
	dir, err := filepath.Abs(filepath.Join(s.cfg.home, "subject-detector"))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	uv, err := installSubjectRuntime(s.ctx, dir)
	if err != nil {
		return err
	}
	script := filepath.Join(dir, "subjects.py")
	for path, contents := range map[string]string{script: scripts.Subjects, script + ".lock": scripts.SubjectsLock} {
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			return err
		}
	}
	ids, err := json.Marshal(photos)
	if err != nil {
		return err
	}
	address := s.URL()
	cmd := exec.CommandContext(s.ctx, uv, "--no-config", "--no-progress", "run",
		"--no-project", "--managed-python", "--python", "3.12", "--locked", "--no-build",
		"--script", script, "--run", run, "--address", address, "--data", s.cfg.Data)
	hideSubjectConsole(cmd)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "UV_CACHE_DIR="+filepath.Join(dir, "cache"),
		"UV_PYTHON_INSTALL_DIR="+filepath.Join(dir, "python"))
	cmd.Stdin = bytes.NewReader(ids)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	lines := bufio.NewScanner(output)
	for lines.Scan() {
		var status subjectProgress
		if json.Unmarshal(lines.Bytes(), &status) == nil {
			update(status)
		}
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("detector exited: %w: %s", err, stderr.String())
	}
	return lines.Err()
}

const uvVersion = "0.12.5"

func subjectRuntimeArchive() (name, digest string, ok bool) {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "windows/amd64":
		return "uv-x86_64-pc-windows-msvc.zip", "4c4d49d8738847d9b71ba319e49a5688c93eac0fe6204b1df24e98528dddf39a", true
	case "linux/amd64":
		return "uv-x86_64-unknown-linux-gnu.tar.gz", "68a509da24b06b4223a1c0175fb5eb5bc79342b76cbeff0cfe51ac3f5b17b6b2", true
	case "darwin/arm64":
		return "uv-aarch64-apple-darwin.tar.gz", "5bb0e5fe008a773c3dbcb97ff79cd89e1241464fe9d2f986d52ad8f1b037bd62", true
	default:
		return "", "", false
	}
}

func installSubjectRuntime(ctx context.Context, dir string) (string, error) {
	name, digest, ok := subjectRuntimeArchive()
	if !ok {
		return "", fmt.Errorf("photo tagging runtime unavailable")
	}
	exe := "uv"
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	dir = filepath.Join(dir, uvVersion)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, exe)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://github.com/astral-sh/uv/releases/download/"+uvVersion+"/"+name, nil)
	if err != nil {
		return "", err
	}
	client := http.Client{Timeout: 2 * time.Minute}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("runtime download returned HTTP %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return "", err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
		return "", fmt.Errorf("runtime download could not be verified")
	}
	data, err = subjectRuntimeExecutable(name, exe, data)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, "runtime-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := tmp.Write(data); err != nil {
		return "", err
	}
	if err := tmp.Chmod(0o700); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	return path, os.Rename(tmp.Name(), path)
}

func subjectRuntimeExecutable(name, exe string, data []byte) ([]byte, error) {
	if strings.HasSuffix(name, ".zip") {
		archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, err
		}
		for _, entry := range archive.File {
			if filepath.Base(entry.Name) != exe || !entry.Mode().IsRegular() {
				continue
			}
			src, err := entry.Open()
			if err != nil {
				return nil, err
			}
			defer src.Close()
			return io.ReadAll(src)
		}
		return nil, fmt.Errorf("runtime archive is missing %s", exe)
	}
	src, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer src.Close()
	archive := tar.NewReader(src)
	for {
		entry, err := archive.Next()
		if err == io.EOF {
			return nil, fmt.Errorf("runtime archive is missing %s", exe)
		}
		if err != nil {
			return nil, err
		}
		if filepath.Base(entry.Name) == exe && entry.Typeflag == tar.TypeReg {
			return io.ReadAll(archive)
		}
	}
}
