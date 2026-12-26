// Package lan works out the addresses a phone can reach this computer on.
package lan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

// Interface is a network adapter with an address devices on its network can reach.
type Interface struct {
	Name string
	IP   net.IP
}

// Interfaces lists usable addresses on active adapters. The IPv4 adapter carrying the
// default route comes first: a phone on the same network as this computer reaches that one.
func Interfaces() []Interface {
	var routed net.IP
	// Connecting a UDP socket only asks the OS to pick a route. Nothing is sent.
	if conn, err := net.Dial("udp4", "192.0.2.1:9"); err == nil {
		routed = conn.LocalAddr().(*net.UDPAddr).IP
		conn.Close()
	}
	adapters, _ := net.Interfaces()
	var out []Interface
	for _, adapter := range adapters {
		if adapter.Flags&net.FlagUp == 0 || adapter.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := adapter.Addrs()
		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipnet.IP
			if !ip.IsGlobalUnicast() {
				continue
			}
			found := Interface{Name: adapter.Name, IP: ip}
			if ip.Equal(routed) {
				out = slices.Insert(out, 0, found)
			} else {
				out = append(out, found)
			}
		}
	}
	return out
}

// Tailscale describes this machine's place on a tailnet.
type Tailscale struct {
	IP  net.IP
	IPs []net.IP
	// Name is the machine's MagicDNS name, without the trailing dot.
	Name string
	// CanCert is true when the tailnet issues HTTPS certificates for Name.
	CanCert bool
}

// FindTailscale asks the local Tailscale client for its state. ok is false when Tailscale is
// absent or not connected.
func FindTailscale(ctx context.Context) (t Tailscale, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := command(ctx, "status", "--json", "--peers=false").Output()
	if err != nil {
		return t, false
	}
	var status struct {
		BackendState string
		CertDomains  []string
		Self         struct {
			DNSName      string
			TailscaleIPs []string
		}
	}
	if json.Unmarshal(out, &status) != nil || status.BackendState != "Running" {
		return t, false
	}
	for _, s := range status.Self.TailscaleIPs {
		if ip := net.ParseIP(s); ip != nil {
			t.IPs = append(t.IPs, ip)
			if t.IP == nil || ip.To4() != nil {
				t.IP = ip
			}
		}
	}
	t.Name = strings.TrimSuffix(status.Self.DNSName, ".")
	if t.IP == nil || t.Name == "" {
		return t, false
	}
	for _, d := range status.CertDomains {
		t.CanCert = t.CanCert || d == t.Name
	}
	return t, true
}

// Certificate fetches the tailnet's HTTPS certificate for name into dir and returns the
// certificate and key paths. Tailscale renews through the same call, so it runs on every start.
func Certificate(ctx context.Context, name, dir string) (cert, key string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cert, key = filepath.Join(dir, name+".crt"), filepath.Join(dir, name+".key")
	out, err := command(ctx, "cert", "--cert-file", cert, "--key-file", key, name).CombinedOutput()
	if err != nil {
		return "", "", errors.New(strings.TrimSpace(string(out)))
	}
	return cert, key, nil
}

// Funnel publishes target until its context is cancelled or the foreground CLI exits.
// ready reports the configuration accepted by the local daemon. Public DNS may take longer.
func Funnel(ctx context.Context, name, target string, ready func(string)) error {
	cfg, err := readServeConfig(ctx)
	if err != nil {
		return err
	}
	port := ""
	for _, candidate := range []string{"10000", "8443", "443"} {
		if !cfg.usesPort(candidate) {
			port = candidate
			break
		}
	}
	if port == "" {
		return errors.New("Tailscale Serve or Funnel already uses ports 443, 8443 and 10000")
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := command(ctx, "funnel", "--bg=false", "--yes", "--https="+port, target)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start Tailscale Funnel: %w", err)
	}
	release, err := tie(cmd)
	if err != nil {
		cancel()
		_ = cmd.Wait()
		return fmt.Errorf("tie Tailscale Funnel to FujiHDR: %w", err)
	}
	defer release()

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	hostPort := net.JoinHostPort(name, port)
	publicHost := hostPort
	if port == "443" {
		publicHost = name
	}
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	deadline := time.NewTimer(45 * time.Second)
	defer deadline.Stop()
	active := false
	var stateError error
loop:
	for {
		select {
		case err := <-done:
			if err == nil {
				err = errors.New("Tailscale Funnel exited")
			}
			if active {
				return err
			}
			return funnelError(err, output.String())
		case <-ctx.Done():
			<-done
			return ctx.Err()
		case <-deadline.C:
			stateError = errors.New("Tailscale Funnel did not start within 45 seconds")
			break loop
		case <-tick.C:
			cfg, err := readServeConfig(ctx)
			switch {
			case err == nil && cfg.publishes(hostPort, target):
				if !active {
					active = true
					deadline.Stop()
					ready("https://" + publicHost)
				}
			case active && ctx.Err() == nil:
				if err != nil {
					stateError = err
				} else {
					stateError = errors.New("Tailscale stopped serving the FujiHDR link")
				}
				break loop
			}
		}
	}
	cancel()
	<-done
	if active {
		return stateError
	}
	return funnelError(stateError, output.String())
}

func funnelError(err error, output string) error {
	if detail := strings.TrimSpace(output); detail != "" {
		return fmt.Errorf("%w: %s", err, detail)
	}
	return err
}

// serveConfig mirrors the fields Tailscale reports through "funnel status --json".
type serveConfig struct {
	TCP map[string]json.RawMessage
	Web map[string]struct {
		Handlers map[string]struct{ Proxy string }
	}
	AllowFunnel map[string]bool
	Foreground  map[string]serveConfig
}

func (c serveConfig) usesPort(port string) bool {
	if _, exists := c.TCP[port]; exists {
		return true
	}
	for _, f := range c.Foreground {
		if f.usesPort(port) {
			return true
		}
	}
	return false
}

func (c serveConfig) publishes(hostPort, target string) bool {
	for _, f := range c.Foreground {
		if f.AllowFunnel[hostPort] && strings.TrimSuffix(f.Web[hostPort].Handlers["/"].Proxy, "/") == target {
			return true
		}
	}
	return false
}

func readServeConfig(ctx context.Context) (serveConfig, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	out, err := command(ctx, "funnel", "status", "--json").Output()
	if err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			return serveConfig{}, funnelError(err, string(exit.Stderr))
		}
		return serveConfig{}, err
	}
	var cfg serveConfig
	if err := json.Unmarshal(out, &cfg); err != nil {
		return serveConfig{}, fmt.Errorf("read Tailscale Funnel status: %w", err)
	}
	return cfg, nil
}

func command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, cli(), args...)
	prepare(cmd)
	return cmd
}

func cli() string {
	if p, err := exec.LookPath("tailscale"); err == nil {
		return p
	}
	if programFiles := os.Getenv("ProgramFiles"); programFiles != "" {
		return filepath.Join(programFiles, "Tailscale", "tailscale.exe")
	}
	if runtime.GOOS == "darwin" {
		for _, name := range []string{"/Applications/Tailscale.app/Contents/MacOS/Tailscale", "/opt/homebrew/bin/tailscale", "/usr/local/bin/tailscale"} {
			if p, err := exec.LookPath(name); err == nil {
				return p
			}
		}
	}
	return "tailscale"
}
