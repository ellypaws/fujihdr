package main

import (
	"context"
	"flag"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"

	"fujihdr"
	"fujihdr/pkg/server"
	"fujihdr/pkg/worker"
)

func main() {
	// Subcommands work on files directly. Without one the program serves the dashboard.
	commands := map[string]func(context.Context, []string) error{"fit-look": fitLook, "render": render}
	if len(os.Args) > 1 {
		if command, ok := commands[os.Args[1]]; ok {
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
			defer stop()
			if err := command(ctx, os.Args[2:]); err != nil {
				slog.Error(os.Args[1], "err", err)
				os.Exit(1)
			}
			return
		}
	}
	library := flag.String("library", "", "folder of camera JPEG and RAF files, read with its subfolders. Without it the folder last chosen in the app is used")
	data := flag.String("data", "data", "folder for rendered files, thumbnails and paired devices")
	export := flag.String("export", "export", "folder batch exports are written into")
	port := flag.Int("port", 32117, "port to serve on")
	tailscaleHTTPS := flag.Bool("tailscale-https", true, "serve HTTPS on the tailnet, which records this machine's tailnet name in public certificate logs")
	headless := flag.Bool("headless", false, "do not open the dashboard in a browser")
	flag.Parse()

	web, err := fs.Sub(fujihdr.Dist, "dist")
	if err != nil {
		slog.Error("embed", "err", err)
		os.Exit(1)
	}
	w, err := worker.Find()
	if err != nil {
		slog.Error("image worker", "err", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	srv, err := server.New(ctx, server.Config{Library: *library, Data: *data, Export: *export, Port: *port, TailscaleHTTPS: *tailscaleHTTPS, Web: web, Worker: w})
	if err != nil {
		slog.Error("start", "err", err)
		os.Exit(1)
	}
	slog.Info("fujihdr", "url", srv.URL(), "library", srv.Library())
	if !*headless {
		if err := exec.Command("rundll32", "url.dll,FileProtocolHandler", srv.URL()).Start(); err != nil {
			slog.Warn("open browser", "err", err)
		}
	}
	if err := srv.Run(ctx); err != nil {
		slog.Error("serve", "err", err)
		os.Exit(1)
	}
}
