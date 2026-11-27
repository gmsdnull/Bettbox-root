//go:build bettboxd

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRootAppReleaseIDsUseFullPayloadHash(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "app-runtime"), 0700); err != nil {
		t.Fatal(err)
	}
	release := strings.Repeat("a", 32)
	if err := rootAppWriteActive(home, release); err != nil {
		t.Fatalf("write full release id: %v", err)
	}
	active, err := os.ReadFile(filepath.Join(home, "app-runtime", "active"))
	if err != nil {
		t.Fatal(err)
	}
	if string(active) != release+"\n" {
		t.Fatalf("active release = %q, want %q", active, release)
	}
	if err := rootAppWriteActive(home, strings.Repeat("a", 16)); err == nil {
		t.Fatal("accepted a truncated release id")
	}
}

func TestRootAppLifecycleCommandsAcceptNetworkScript(t *testing.T) {
	for _, verb := range []string{
		"serve", "app-run", "app-stop", "app-supervise", "app-info", "app-restore", "app-uninstall",
	} {
		if !rootVerbNeedsNetworkScript(verb) {
			t.Errorf("%s must accept --network-script", verb)
		}
	}
	for _, verb := range []string{"pair", "rotate", "ctl", "import"} {
		if rootVerbNeedsNetworkScript(verb) {
			t.Errorf("%s must not require --network-script", verb)
		}
	}
}

func TestRootAppPathsAcceptPayloadReleaseID(t *testing.T) {
	home := t.TempDir()
	for _, length := range []int{32, 16, 64} {
		release := filepath.Join(home, "app-runtime", "releases", strings.Repeat("a", length))
		if err := os.MkdirAll(release, 0700); err != nil {
			t.Fatal(err)
		}
		executable, network := filepath.Join(release, "bettboxd"), filepath.Join(release, "network.sh")
		for _, path := range []string{executable, network} {
			if err := os.WriteFile(path, []byte("test"), 0700); err != nil {
				t.Fatal(err)
			}
		}
		err := rootAppPaths(home, executable, network)
		if (err == nil) != (length == 32) {
			t.Errorf("release length %d: %v", length, err)
		}
	}
}
