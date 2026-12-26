package server

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"fujihdr/pkg/library"
	"fujihdr/pkg/photo"
	"fujihdr/pkg/worker"
)

// pipeline is part of every rendering's hash. Raise it when the same inputs would now
// produce a different file.
const pipeline = "7"

const (
	thumbSide = 640
	// keptAnalyses bounds memory: each analysis holds about 60 MB of aligned RAW.
	keptAnalyses = 6
	// keptDetails is how many of the remembered analyses keep their demosaiced RAW, about
	// 150 MB each.
	keptDetails = 2
	// keptRenderings is how many earlier recipes of a photograph stay on disk beside the
	// current one, so a device still loading the previous file is not cut off.
	keptRenderings = 2
	// heicQuality sets the HEVC quantiser. At 80 a 26 megapixel photograph is about 10 MB.
	heicQuality = 80
)

// rendering is a finished gain-map JPEG for one recipe.
type rendering struct {
	// Hash names the file. It covers the recipe, the source files and the pipeline.
	Hash string `json:"hash"`
	photo.Result
	// Analysis is what was measured from the RAW and JPEG pair.
	Analysis json.RawMessage `json:"analysis"`
	// Check is set once an independent decode has confirmed the file.
	Check *photo.Check `json:"check,omitempty"`
}

// renderer makes and caches everything derived from the library: analyses in memory,
// gain-map JPEGs and thumbnails on disk.
type renderer struct {
	version string
	colors  map[int][]byte
	// ctx ends when the server stops, which stops work no request is waiting for.
	ctx     context.Context
	worker  worker.Worker
	dir     string
	thumbs  string
	scratch string

	// heavy bounds analyses and full-size decodes, which each hold a whole photograph in memory.
	heavy chan struct{}
	// light bounds renders from a finished analysis.
	light chan struct{}

	analyses   flight[*photo.Analysis]
	develops   flight[struct{}]
	renders    flight[*rendering]
	heics      flight[string]
	thumbnails flight[string]
	movies     flight[string]
	videoSlots chan struct{}

	mu     sync.Mutex
	recent []analysed
}

// analysed is a remembered analysis, or the reason a pair could not be analysed.
type analysed struct {
	key string
	a   *photo.Analysis
	err error
}

func newRenderer(ctx context.Context, w worker.Worker, data string) *renderer {
	cpus := runtime.NumCPU()
	colors := map[int][]byte{}
	version := pipeline
	if content, err := os.ReadFile(filepath.Join(data, "looks.json")); err == nil {
		if json.Unmarshal(content, &colors) != nil || colors == nil {
			colors = map[int][]byte{}
		}
		if len(colors) > 0 {
			version += fmt.Sprintf("-%x", sha256.Sum256(content))
		}
	}
	return new(renderer{
		ctx:        ctx,
		version:    version,
		colors:     colors,
		worker:     w,
		dir:        filepath.Join(data, "derivatives"),
		thumbs:     filepath.Join(data, "thumbs"),
		scratch:    filepath.Join(data, "scratch"),
		heavy:      make(chan struct{}, min(max(cpus/2, 2), 8)),
		light:      make(chan struct{}, max(cpus, 2)),
		videoSlots: make(chan struct{}, 2),
	})
}

// flight runs one call per key at a time and hands its result to everyone who asked meanwhile.
// The call keeps running when a caller gives up, so the next caller finds it done.
type flight[T any] struct {
	mu    sync.Mutex
	calls map[string]*call[T]
}

type call[T any] struct {
	done chan struct{}
	v    T
	err  error
}

func (f *flight[T]) do(ctx context.Context, key string, fn func() (T, error)) (T, error) {
	f.mu.Lock()
	c, running := f.calls[key]
	if !running {
		if f.calls == nil {
			f.calls = map[string]*call[T]{}
		}
		c = new(call[T]{done: make(chan struct{})})
		f.calls[key] = c
		go func() {
			c.v, c.err = fn()
			f.mu.Lock()
			delete(f.calls, key)
			f.mu.Unlock()
			close(c.done)
		}()
	}
	f.mu.Unlock()

	select {
	case <-c.done:
		return c.v, c.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

// take waits for a slot. ok is false when the server is stopping.
func (rd *renderer) take(slots chan struct{}) (release func(), ok bool) {
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, true
	case <-rd.ctx.Done():
		return nil, false
	}
}

// widest is the most photographs that can be worked on at once.
func (rd *renderer) widest() int {
	return cap(rd.heavy)
}

// sourceKey changes whenever either file of a photograph is replaced.
func sourceKey(a library.Asset) string {
	var b strings.Builder
	for _, file := range []string{a.Source, a.RAF} {
		if info, err := os.Stat(file); err == nil {
			fmt.Fprintf(&b, "%s\x00%d\x00%d\x00", filepath.Base(file), info.Size(), info.ModTime().UnixNano())
		}
	}
	return b.String()
}

func renderHash(pipeline string, a library.Asset, recipe photo.Recipe) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s%g\x00%g\x00%g\x00%t", pipeline, sourceKey(a), recipe.Strength, recipe.HeadroomStops, recipe.Recover, recipe.Develops()))
	return hex.EncodeToString(sum[:8])
}

func (rd *renderer) file(id, hash string) string {
	return filepath.Join(rd.dir, id, hash+".jpg")
}

func (rd *renderer) sidecar(id, hash string) string {
	return filepath.Join(rd.dir, id, hash+".json")
}

// load returns the rendering stored under hash, or nil.
func (rd *renderer) load(id, hash string) *rendering {
	data, err := os.ReadFile(rd.sidecar(id, hash))
	if err != nil {
		return nil
	}
	var r rendering
	if json.Unmarshal(data, &r) != nil || r.Hash != hash {
		return nil
	}
	if _, err := os.Stat(rd.file(id, hash)); err != nil {
		return nil
	}
	return &r
}

// cached returns the rendering already on disk for a recipe, or nil.
func (rd *renderer) cached(a library.Asset, recipe photo.Recipe) *rendering {
	return rd.load(a.ID, renderHash(rd.version, a, recipe))
}

// analysis measures a pair once and remembers the result for the recipes that follow.
func (rd *renderer) analysis(ctx context.Context, a library.Asset) (*photo.Analysis, error) {
	key := analysisKey(a)
	if an, err, ok := rd.remembered(key); ok {
		return an, err
	}
	return rd.analyses.do(ctx, key, func() (*photo.Analysis, error) {
		release, ok := rd.take(rd.heavy)
		if !ok {
			return nil, rd.ctx.Err()
		}
		defer release()
		scratch, err := os.MkdirTemp(rd.scratch, "analyze")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(scratch)
		an, err := photo.Analyze(rd.ctx, rd.worker, a.RAF, a.Source, scratch)
		if rd.ctx.Err() != nil {
			return nil, rd.ctx.Err()
		}
		// A failure before anything was measured, such as an unreadable file, may not repeat.
		if an != nil {
			if err == nil {
				an.UseColors(rd.colors[an.Camera.Fuji.FilmMode])
			}
			rd.remember(analysed{key, an, err})
		}
		return an, err
	})
}

func analysisKey(a library.Asset) string {
	return a.ID + "\x00" + sourceKey(a)
}

// develop demosaics a photograph's RAW for recipes that take detail from it.
func (rd *renderer) develop(ctx context.Context, a library.Asset) error {
	an, err := rd.analysis(ctx, a)
	if err != nil || an.Developed() {
		return err
	}
	_, err = rd.develops.do(ctx, analysisKey(a), func() (struct{}, error) {
		release, ok := rd.take(rd.heavy)
		if !ok {
			return struct{}{}, rd.ctx.Err()
		}
		defer release()
		scratch, err := os.MkdirTemp(rd.scratch, "develop")
		if err != nil {
			return struct{}{}, err
		}
		defer os.RemoveAll(scratch)
		err = an.Develop(rd.ctx, rd.worker, scratch)
		rd.trim()
		return struct{}{}, err
	})
	return err
}

// developed reports whether a photograph's demosaiced RAW is in memory, so a recipe that
// needs it renders without the wait.
func (rd *renderer) developed(a library.Asset) bool {
	an, _, ok := rd.remembered(analysisKey(a))
	return ok && an != nil && an.Developed()
}

// trim drops the demosaiced RAW of all but the analyses used most recently.
func (rd *renderer) trim() {
	rd.mu.Lock()
	defer rd.mu.Unlock()
	for _, e := range rd.recent[:max(len(rd.recent)-keptDetails, 0)] {
		if e.a != nil {
			e.a.Trim()
		}
	}
}

func (rd *renderer) remembered(key string) (*photo.Analysis, error, bool) {
	rd.mu.Lock()
	defer rd.mu.Unlock()
	i := slices.IndexFunc(rd.recent, func(e analysed) bool { return e.key == key })
	if i < 0 {
		return nil, nil, false
	}
	e := rd.recent[i]
	rd.recent = append(slices.Delete(rd.recent, i, i+1), e)
	return e.a, e.err, true
}

func (rd *renderer) remember(e analysed) {
	rd.mu.Lock()
	defer rd.mu.Unlock()
	rd.recent = append(rd.recent, e)
	if len(rd.recent) > keptAnalyses {
		rd.recent = slices.Delete(rd.recent, 0, len(rd.recent)-keptAnalyses)
	}
}

// warm starts analysing a photograph nobody has asked to render yet, so the first recipe
// change answers quickly.
func (rd *renderer) warm(a library.Asset) {
	go rd.analysis(rd.ctx, a)
}

// render returns the gain-map JPEG for a recipe, making it on first use. With verify it also
// confirms the file through an independent decode.
func (rd *renderer) render(ctx context.Context, a library.Asset, recipe photo.Recipe, verify bool) (*rendering, error) {
	hash := renderHash(rd.version, a, recipe)
	// A caller that joins a render started without verify gets an unchecked file back, and
	// the second pass then only runs the check.
	for range 2 {
		if r := rd.load(a.ID, hash); r != nil && (!verify || r.Check != nil) {
			return r, nil
		}
		r, err := rd.renders.do(ctx, a.ID+"/"+hash, func() (*rendering, error) {
			return rd.make(a, recipe, hash, verify)
		})
		if err != nil || !verify || r.Check != nil {
			return r, err
		}
	}
	return rd.load(a.ID, hash), nil
}

func (rd *renderer) make(a library.Asset, recipe photo.Recipe, hash string, verify bool) (*rendering, error) {
	an, err := rd.analysis(rd.ctx, a)
	if err != nil {
		return nil, err
	}
	if a.RAWOnly || recipe.Develops() {
		if err := rd.develop(rd.ctx, a); err != nil {
			return nil, err
		}
	}
	release, ok := rd.take(rd.light)
	if !ok {
		return nil, rd.ctx.Err()
	}
	defer release()
	scratch, err := os.MkdirTemp(rd.scratch, "render")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(scratch)

	out := rd.file(a.ID, hash)
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return nil, err
	}
	r := rd.load(a.ID, hash)
	if r == nil {
		res, err := an.Render(rd.ctx, rd.worker, recipe, out, scratch)
		if err != nil {
			return nil, err
		}
		measured, err := json.Marshal(an)
		if err != nil {
			return nil, err
		}
		r = new(rendering{Hash: hash, Result: res, Analysis: measured})
	}
	if verify && r.Check == nil {
		check, err := an.Verify(rd.ctx, rd.worker, recipe, out, scratch)
		if err != nil {
			os.Remove(out)
			os.Remove(rd.sidecar(a.ID, hash))
			return nil, err
		}
		r.Check = &check
	}
	saveJSON(rd.sidecar(a.ID, hash), r)
	return r, nil
}

// heic returns a rendering as a gain-map HEIC, converting it on first use. The JPEG stays the
// form browsers are shown. With a place, the HEIC records it, and takes the room of the one
// made for the place before.
func (rd *renderer) heic(ctx context.Context, id, hash string, at *place) (string, error) {
	name := hash
	if at != nil {
		name += "." + at.key()
	}
	out := filepath.Join(rd.dir, id, name+".heic")
	if _, err := os.Stat(out); err == nil {
		return out, nil
	}
	return rd.heics.do(ctx, out, func() (string, error) {
		release, ok := rd.take(rd.heavy)
		if !ok {
			return "", rd.ctx.Err()
		}
		defer release()
		in, partial := rd.file(id, hash), out+".partial"
		if at != nil {
			// The converter carries the JPEG's EXIF over, so the place goes into a copy of that.
			tagged := filepath.Join(rd.scratch, id+"."+name+".jpg")
			defer os.Remove(tagged)
			if err := copyFile(in, tagged, at); err != nil {
				return "", err
			}
			in = tagged
		}
		if err := rd.worker.HEIC(rd.ctx, in, partial, heicQuality); err != nil {
			os.Remove(partial)
			return "", err
		}
		if err := os.Rename(partial, out); err != nil {
			return "", err
		}
		others, _ := filepath.Glob(filepath.Join(rd.dir, id, hash+".*.heic"))
		for _, other := range others {
			// One a device is still downloading stays until the next place change.
			if other != out {
				os.Remove(other)
			}
		}
		return out, nil
	})
}

// prune deletes a photograph's renderings other than keep and the few made most recently.
func (rd *renderer) prune(id, keep string) {
	dir := filepath.Join(rd.dir, id)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type old struct {
		hash string
		at   int64
	}
	var others []old
	for _, e := range entries {
		hash, isJPEG := strings.CutSuffix(e.Name(), ".jpg")
		if !isJPEG || hash == keep {
			continue
		}
		if info, err := e.Info(); err == nil {
			others = append(others, old{hash, info.ModTime().UnixNano()})
		}
	}
	slices.SortFunc(others, func(a, b old) int { return cmp.Compare(b.at, a.at) })
	for _, o := range others[min(keptRenderings, len(others)):] {
		// A file a device is still downloading stays until a later prune.
		if os.Remove(rd.file(id, o.hash)) == nil {
			os.Remove(rd.sidecar(id, o.hash))
			os.Remove(filepath.Join(rd.thumbs, id+"-"+o.hash+".jpg"))
			heics, _ := filepath.Glob(filepath.Join(dir, o.hash+"*.heic"))
			for _, heic := range heics {
				os.Remove(heic)
			}
		}
	}
}

func (rd *renderer) preview(ctx context.Context, id, hash string) (string, error) {
	out := filepath.Join(rd.thumbs, id+"-"+hash+".jpg")
	if _, err := os.Stat(out); err == nil {
		return out, nil
	}
	return rd.thumbnails.do(ctx, out, func() (string, error) {
		release, ok := rd.take(rd.heavy)
		if !ok {
			return "", rd.ctx.Err()
		}
		defer release()
		tmp := out + ".partial"
		defer os.Remove(tmp)
		if err := rd.worker.Preview(rd.ctx, rd.file(id, hash), tmp); err != nil {
			return "", err
		}
		return out, os.Rename(tmp, out)
	})
}

func (rd *renderer) thumb(ctx context.Context, a *asset) (string, error) {
	sum := sha256.Sum256([]byte(sourceKey(a.Asset)))
	out := filepath.Join(rd.thumbs, fmt.Sprintf("%s-%s-%d.jpg", a.ID, hex.EncodeToString(sum[:4]), thumbSide))
	if _, err := os.Stat(out); err == nil {
		return out, nil
	}
	return rd.thumbnails.do(ctx, out, func() (string, error) {
		release, ok := rd.take(rd.heavy)
		if !ok {
			return "", rd.ctx.Err()
		}
		defer release()
		if a.Video {
			return out, a.poster(rd.ctx, out)
		}
		img, err := photo.Thumbnail(a.Source, thumbSide)
		if err != nil {
			return "", err
		}
		tmp := out + ".partial"
		f, err := os.Create(tmp)
		if err != nil {
			return "", err
		}
		w := bufio.NewWriter(f)
		err = jpeg.Encode(w, img, new(jpeg.Options{Quality: 82}))
		if err == nil {
			err = w.Flush()
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(tmp)
			return "", err
		}
		return out, os.Rename(tmp, out)
	})
}
