//go:build bettboxd

package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	C "github.com/metacubex/mihomo/constant"
)

func TestValidRootNetwork(t *testing.T) {
	for _, mode := range []string{rootNetworkTPROXY, rootNetworkTUN} {
		if !validRootNetwork(mode) {
			t.Fatalf("%q must be a valid capture mode", mode)
		}
	}
	for _, mode := range []string{"", "TUN", "tun ", "tproxy ", "explicit", "vpn"} {
		if validRootNetwork(mode) {
			t.Fatalf("%q must not be a valid capture mode", mode)
		}
	}
}

func TestNetworkModeSelection(t *testing.T) {
	explicit := &rootDaemon{}
	if got := explicit.networkMode(); got != "explicit" {
		t.Fatalf("no network script must report explicit, got %q", got)
	}
	managed := &rootDaemon{network: "/data/adb/bettbox/scripts/network.sh"}
	if got := managed.networkMode(); got != rootNetworkTPROXY {
		t.Fatalf("empty intent must default to tproxy, got %q", got)
	}
	managed.intent.Network = rootNetworkTUN
	if got := managed.networkMode(); got != rootNetworkTUN {
		t.Fatalf("tun intent must report tun, got %q", got)
	}
	managed.intent.Network = "bogus"
	if got := managed.networkMode(); got != rootNetworkTPROXY {
		t.Fatalf("unknown intent must fall back to tproxy, got %q", got)
	}
}

// A TUN device name, stack and addresses are daemon policy, never profile input.
func TestTunOptionsAreFixed(t *testing.T) {
	opts := rootTunOptions()
	if !opts.Enable || opts.Device != rootTunDevice || opts.Stack != C.TunGvisor || opts.MTU != rootTunMTU {
		t.Fatalf("unexpected tun options: %+v", opts)
	}
	if opts.AutoRoute || opts.AutoRedirect || opts.AutoDetectInterface {
		t.Fatal("routing must stay with network.sh")
	}
	if len(opts.Inet4Address) != 1 || opts.Inet4Address[0].String() != rootTunInet4 {
		t.Fatalf("unexpected IPv4 address: %v", opts.Inet4Address)
	}
	if len(opts.Inet6Address) != 1 || opts.Inet6Address[0].String() != rootTunInet6 {
		t.Fatalf("unexpected IPv6 address: %v", opts.Inet6Address)
	}
	if len(opts.DNSHijack) != 0 {
		t.Fatal("DNS must use the shared transparent resolver, not tun hijack")
	}
}

func dropinHome(t *testing.T) *rootDaemon {
	t.Helper()
	home := t.TempDir()
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	d := &rootDaemon{home: home}
	if err := os.MkdirAll(filepath.Join(home, "config"), 0700); err != nil {
		t.Fatal(err)
	}
	return d
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDropinPayloadAndFingerprint(t *testing.T) {
	d := dropinHome(t)
	writeFile(t, d.dropinYAMLPath(), "mode: rule\nproxies: []\n")
	writeFile(t, filepath.Join(d.dropinFilesPath(), "providers", "geo.yaml"), "payload:\n  - 1.1.1.1\n")

	p, first, err := d.readDropin()
	if err != nil {
		t.Fatal(err)
	}
	if p.ProfileID != rootDropinID || p.ProfileName != rootDropinYAML {
		t.Fatalf("unexpected profile identity: %+v", p)
	}
	raw, err := base64.StdEncoding.DecodeString(p.Files["providers/geo.yaml"])
	if err != nil || string(raw) != "payload:\n  - 1.1.1.1\n" {
		t.Fatalf("provider upload is wrong: %q %v", raw, err)
	}
	if _, again, _ := d.readDropin(); again != first {
		t.Fatal("fingerprint must be stable for unchanged input")
	}

	writeFile(t, filepath.Join(d.dropinFilesPath(), "providers", "geo.yaml"), "payload:\n  - 8.8.8.8\n")
	if _, changed, _ := d.readDropin(); changed == first {
		t.Fatal("editing a provider must change the fingerprint")
	}

	writeFile(t, d.dropinYAMLPath(), "mode: global\nproxies: []\n")
	if _, changed, _ := d.readDropin(); changed == first {
		t.Fatal("editing the profile must change the fingerprint")
	}
}

func TestDropinRejectsUnsafeInput(t *testing.T) {
	cases := map[string]func(d *rootDaemon){
		"provider outside providers/ or rules/": func(d *rootDaemon) {
			writeFile(t, d.dropinYAMLPath(), "mode: rule\n")
			writeFile(t, filepath.Join(d.dropinFilesPath(), "evil.yaml"), "x: 1\n")
		},
		"nested provider outside the allowlist": func(d *rootDaemon) {
			writeFile(t, d.dropinYAMLPath(), "mode: rule\n")
			writeFile(t, filepath.Join(d.dropinFilesPath(), "providers", "..", "escape.yaml"), "x: 1\n")
		},
		"empty profile": func(d *rootDaemon) {
			writeFile(t, d.dropinYAMLPath(), "   \n\n")
		},
		"empty provider file": func(d *rootDaemon) {
			writeFile(t, d.dropinYAMLPath(), "mode: rule\n")
			writeFile(t, filepath.Join(d.dropinFilesPath(), "rules", "empty.yaml"), "")
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			d := dropinHome(t)
			build(d)
			if _, _, err := d.readDropin(); err == nil {
				t.Fatal("unsafe drop-in input must be rejected")
			}
		})
	}
}

func TestDropinMissingProfileIsNotAnError(t *testing.T) {
	d := dropinHome(t)
	if _, _, err := d.readDropin(); !os.IsNotExist(err) {
		t.Fatalf("missing incoming.yml must surface os.ErrNotExist, got %v", err)
	}
}

func TestImportDropinQueuesProfile(t *testing.T) {
	d := dropinHome(t)
	src := filepath.Join(t.TempDir(), "profile.yaml")
	writeFile(t, src, "mode: rule\nproxies: []\n")
	if _, err := importDropin(d.home, src); err != nil {
		t.Fatal(err)
	}
	p, _, err := d.readDropin()
	if err != nil {
		t.Fatal(err)
	}
	if p.YAML != "mode: rule\nproxies: []\n" {
		t.Fatalf("queued profile differs: %q", p.YAML)
	}
	if _, err := importDropin(d.home, "relative.yaml"); err == nil {
		t.Fatal("import must require an absolute source path")
	}
}

func TestDropinRecordRoundTrip(t *testing.T) {
	d := dropinHome(t)
	if err := os.MkdirAll(filepath.Join(d.home, "state"), 0700); err != nil {
		t.Fatal(err)
	}
	want := rootDropin{Fingerprint: "abc", Revision: 3, At: 42, File: rootDropinYAML}
	d.saveDropin(want)
	reloaded := &rootDaemon{home: d.home}
	reloaded.loadDropin()
	if reloaded.dropin != want {
		t.Fatalf("drop-in record did not survive a restart: %+v", reloaded.dropin)
	}
}
