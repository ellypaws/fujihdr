package main

import (
	"context"
	"errors"
	"flag"
	"io/fs"
	"log/slog"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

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
	var libraries []string
	flag.Func("library", "folder to scan recursively, repeat for more folders. Replaces the saved list", func(dir string) error {
		if strings.TrimSpace(dir) == "" {
			return errors.New("provide a folder path")
		}
		libraries = append(libraries, dir)
		return nil
	})
	data := flag.String("data", "", "folder for settings, paired devices and renders. Defaults to FujiHDR under the user cache directory")
	export := flag.String("export", "", "initial export folder. Defaults to FujiHDR Exports under your home folder")
	port := flag.Int("port", 32117, "port to serve on")
	var listen netip.Addr
	flag.Func("listen", "local interface IP to share on. Defaults to all interfaces", func(value string) error {
		addr, err := netip.ParseAddr(value)
		if err != nil || addr.Zone() != "" || addr.IsMulticast() || addr.IsLinkLocalUnicast() {
			return errors.New("provide an interface IP such as 192.168.1.42")
		}
		listen = addr.Unmap()
		return nil
	})
	tailscaleHTTPS := flag.Bool("tailscale-https", false, "serve HTTPS on the tailnet, which records this machine's tailnet name in public certificate logs")
	headless := flag.Bool("headless", false, "do not open the dashboard in a browser")
	funnel := flag.Bool("funnel", false, "publish the app on the internet through Tailscale Funnel while it runs. Visitors still need a pairing link")
	insecure := flag.Bool("insecure", false, "give anyone who reaches the server full access without pairing")
	flag.Parse()
	if flag.NArg() > 0 || *port < 1 || *port > 65535 || *tailscaleHTTPS && *port == 65535 || *insecure && *funnel {
		slog.Error("use -library for each folder, a valid port and pairing for Funnel")
		flag.Usage()
		os.Exit(2)
	}
	if *data == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			slog.Error("choose a writable folder with -data", "err", err)
			os.Exit(1)
		}
		*data = filepath.Join(cache, "FujiHDR")
	}
	if *export == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			slog.Error("choose an export folder with -export", "err", err)
			os.Exit(1)
		}
		*export = filepath.Join(home, "FujiHDR Exports")
	}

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

	srv, err := server.New(ctx, server.Config{
		Libraries: libraries, Data: *data, Export: *export, Port: *port, Listen: listen, OpenBrowser: !*headless,
		TailscaleHTTPS: *tailscaleHTTPS, Funnel: *funnel, Insecure: *insecure, Web: web, Worker: w,
	})
	if err != nil {
		slog.Error("start", "err", err)
		os.Exit(1)
	}
	slog.Info("fujihdr", "url", srv.URL(), "library", srv.Library())
	if err := srv.Run(ctx); err != nil {
		slog.Error("serve", "err", err)
		os.Exit(1)
	}
}
