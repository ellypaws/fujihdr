package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"fujihdr/pkg/library"
	"fujihdr/pkg/photo"
	"fujihdr/pkg/worker"
)

// fitLook measures a film simulation's color rendering from a folder of RAW and JPEG pairs
// and writes it where the next build embeds it.
func fitLook(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("fit-look", flag.ExitOnError)
	film := flags.Int("film", 512, "Fujifilm film mode code to fit, 512 is Velvia")
	out := flags.String("out", "", "file to write, by default pkg/photo/looks/<film>.look")
	scratch := flags.String("scratch", filepath.Join("data", "scratch"), "folder for temporary files")
	flags.Parse(args)
	if flags.NArg() != 1 {
		return fmt.Errorf("usage: fujihdr fit-look [flags] <folder of pairs>")
	}
	if *out == "" {
		*out = filepath.Join("pkg", "photo", "looks", fmt.Sprintf("%d.look", *film))
	}
	w, err := worker.Find()
	if err != nil {
		return err
	}
	assets, err := library.Scan(flags.Arg(0))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*scratch, 0o755); err != nil {
		return err
	}

	fit := photo.NewLookFit()
	// Each pair in flight holds a decoded RAW and JPEG in memory.
	slots := make(chan struct{}, min(max(runtime.NumCPU()/4, 1), 6))
	var wg sync.WaitGroup
	for _, a := range assets {
		if !a.HasRAW || a.RAWOnly {
			continue
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			dir, err := os.MkdirTemp(*scratch, "fit")
			if err != nil {
				slog.Warn("skipped", "photo", a.Name, "err", err)
				return
			}
			defer os.RemoveAll(dir)
			an, err := photo.Analyze(ctx, w, a.RAF, a.Source, dir)
			if err != nil {
				slog.Warn("skipped", "photo", a.Name, "err", err)
				return
			}
			if an.Camera.Fuji.FilmMode != *film {
				return
			}
			if err := fit.Add(an); err != nil {
				slog.Warn("skipped", "photo", a.Name, "err", err)
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}

	data, report, err := fit.Finish()
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		return err
	}
	fmt.Printf("%s: %s\n", *out, report)
	return nil
}
