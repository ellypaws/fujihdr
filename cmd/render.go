package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fujihdr/pkg/photo"
	"fujihdr/pkg/worker"
)

// render writes gain-map JPEGs for RAW files named on the command line, without the server.
func render(ctx context.Context, args []string) error {
	recipe := photo.DefaultRecipe()
	flags := flag.NewFlagSet("render", flag.ExitOnError)
	flags.Float64Var(&recipe.Strength, "strength", recipe.Strength, "highlight strength, 0 to 1")
	flags.Float64Var(&recipe.HeadroomStops, "headroom", recipe.HeadroomStops, "stops above SDR white, 0.25 to 4")
	flags.Float64Var(&recipe.Recover, "recover", recipe.Recover, "highlight recovery in the SDR rendition, 0 to 1")
	flags.BoolVar(&recipe.Detail, "detail", recipe.Detail, "take recovered areas from the RAW at full resolution")
	out := flags.String("out", "", "folder to write into, by default the RAW file's folder")
	verify := flags.Bool("verify", false, "decode each result independently and compare it with the plan")
	flags.Parse(args)
	if flags.NArg() == 0 {
		return fmt.Errorf("usage: fujihdr render [flags] <file.RAF>...")
	}
	w, err := worker.Find()
	if err != nil {
		return err
	}
	scratch, err := os.MkdirTemp("", "fujihdr")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)

	for _, raf := range flags.Args() {
		stem := strings.TrimSuffix(raf, filepath.Ext(raf))
		dir := *out
		if dir == "" {
			dir = filepath.Dir(raf)
		}
		target := filepath.Join(dir, filepath.Base(stem)+" HDR.jpg")
		start := time.Now()
		source := raf
		entries, err := os.ReadDir(filepath.Dir(raf))
		if err != nil {
			return err
		}
		for _, entry := range entries {
			ext := filepath.Ext(entry.Name())
			if entry.Type().IsRegular() && (strings.EqualFold(ext, ".jpg") || strings.EqualFold(ext, ".jpeg")) &&
				strings.EqualFold(strings.TrimSuffix(entry.Name(), ext), filepath.Base(stem)) {
				source = filepath.Join(filepath.Dir(raf), entry.Name())
				break
			}
		}
		an, err := photo.Analyze(ctx, w, raf, source, scratch)
		if err != nil {
			return fmt.Errorf("%s: %w", raf, err)
		}
		analysed := time.Since(start)
		res, err := an.Render(ctx, w, recipe, target, scratch)
		if err != nil {
			return fmt.Errorf("%s: %w", raf, err)
		}
		fmt.Printf("%s: peak %.2f stops, %.1f%% lifted, JPEG clips %.1f%%, RAW %.1f%%, scene headroom %.2f stops, analysed in %s, rendered in %s\n",
			target, res.PeakStops, res.Boosted*100, an.ClippedJPEG*100, an.ClippedRAW*100, an.SceneHeadroom,
			analysed.Round(time.Millisecond), (time.Since(start) - analysed).Round(time.Millisecond))
		if *verify {
			check, err := an.Verify(ctx, w, recipe, target, scratch)
			if err != nil {
				return fmt.Errorf("%s: %w", raf, err)
			}
			fmt.Printf("  decoder agrees within %.3f stops, decoded peak %.2f stops\n", check.PlanError, check.PeakStops)
		}
	}
	return nil
}
