// Package lan works out the addresses a phone can reach this computer on.
package lan

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Interface is a network adapter with the IPv4 address devices on its network reach.
type Interface struct {
	Name string
	IP   net.IP
}

// Interfaces lists the adapters that are up and hold an IPv4 address. The one carrying the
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
			ip := ipnet.IP.To4()
			if ip == nil || ip.IsLinkLocalUnicast() {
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
	IP net.IP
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
	out, err := exec.CommandContext(ctx, cli(), "status", "--json").Output()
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
		if ip := net.ParseIP(s); ip != nil && ip.To4() != nil {
			t.IP = ip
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
	out, err := exec.CommandContext(ctx, cli(), "cert", "--cert-file", cert, "--key-file", key, name).CombinedOutput()
	if err != nil {
		return "", "", errors.New(strings.TrimSpace(string(out)))
	}
	return cert, key, nil
}

func cli() string {
	if p, err := exec.LookPath("tailscale"); err == nil {
		return p
	}
	return filepath.Join(os.Getenv("ProgramFiles"), "Tailscale", "tailscale.exe")
}
