//go:build bettboxd

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func rootAppBootTestHome(t *testing.T) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "bettbox")
	if err := rootInitHome(home); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestRootAppBootInstallIsIdempotentAndKeepsIntent(t *testing.T) {
	home := rootAppBootTestHome(t)
	intent := []byte(`{"desiredRunning":false,"revision":22}`)
	intentPath := filepath.Join(home, "state", "active.json")
	if err := rootAtomicWrite(intentPath, intent); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := rootAppInstallBoot(home); err != nil {
			t.Fatal(err)
		}
	}
	script, err := os.ReadFile(rootAppBootPath(home))
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		"#!/system/bin/sh\n", "getprop sys.boot_completed", "app-runtime/active",
		"${#release}", "*[!0-9a-f]*", "app-run --data-dir", "app-boot.log",
	} {
		if !bytes.Contains(script, []byte(expected)) {
			t.Errorf("startup script lacks %q", expected)
		}
	}
	if bytes.Contains(script, []byte(" ctl ")) {
		t.Fatal("startup must not override the saved running intent")
	}
	saved, err := os.ReadFile(intentPath)
	if err != nil || !bytes.Equal(saved, intent) {
		t.Fatalf("startup registration changed saved intent: %s, %v", saved, err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(rootAppBootPath(home))
		if err != nil || st.Mode().Perm() != 0700 {
			t.Fatalf("startup script permissions: %v, %v", st, err)
		}
	}
}

func TestRootAppBootPreservesForeignScript(t *testing.T) {
	home := rootAppBootTestHome(t)
	path := rootAppBootPath(home)
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	foreign := []byte("#!/system/bin/sh\n# somebody else's script\n")
	if err := os.WriteFile(path, foreign, 0700); err != nil {
		t.Fatal(err)
	}
	if err := rootAppInstallBoot(home); err == nil {
		t.Fatal("overwrote a foreign startup script")
	}
	if err := rootAppRemoveBoot(home); err == nil {
		t.Fatal("removed a foreign startup script")
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, foreign) {
		t.Fatalf("foreign startup script changed: %q, %v", got, err)
	}
}

func TestRootAppBootRejectsSymbolicLinks(t *testing.T) {
	for _, directory := range []bool{false, true} {
		t.Run(map[bool]string{false: "script", true: "directory"}[directory], func(t *testing.T) {
			home := rootAppBootTestHome(t)
			path := rootAppBootPath(home)
			destination := filepath.Join(filepath.Dir(home), "foreign")
			if directory {
				if err := os.Mkdir(destination, 0700); err != nil {
					t.Fatal(err)
				}
				path = filepath.Dir(path)
			} else {
				if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(destination, []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(destination, path); err != nil {
				t.Skipf("symbolic links unavailable: %v", err)
			}
			if err := rootAppInstallBoot(home); err == nil {
				t.Fatal("followed a symbolic link while installing startup")
			}
			if err := rootAppRemoveBoot(home); err == nil {
				t.Fatal("followed a symbolic link while removing startup")
			}
		})
	}
}

func TestRootAppBootRemoveIsScopedAndIdempotent(t *testing.T) {
	home := rootAppBootTestHome(t)
	if err := rootAppRemoveBoot(home); err != nil {
		t.Fatal(err)
	}
	if err := rootAppInstallBoot(home); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(rootAppBootPath(home)), "another-service.sh")
	if err := os.WriteFile(other, []byte("keep"), 0700); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := rootAppRemoveBoot(home); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(rootAppBootPath(home)); !os.IsNotExist(err) {
		t.Fatalf("startup script still present: %v", err)
	}
	if body, err := os.ReadFile(other); err != nil || string(body) != "keep" {
		t.Fatalf("another startup script was changed: %q, %v", body, err)
	}
}

func TestRootAppUninstallAndFirstInstallRollbackCleanBoot(t *testing.T) {
	for _, rollback := range []bool{false, true} {
		t.Run(map[bool]string{false: "uninstall", true: "rollback"}[rollback], func(t *testing.T) {
			home := rootAppBootTestHome(t)
			appDir := filepath.Join(home, "app-runtime")
			if err := os.Mkdir(appDir, 0700); err != nil {
				t.Fatal(err)
			}
			for name, value := range map[string]string{"active": strings.Repeat("a", 32), "owner": "previous_release=\n"} {
				if err := rootAtomicWrite(filepath.Join(appDir, name), []byte(value)); err != nil {
					t.Fatal(err)
				}
			}
			profile := filepath.Join(home, "state", "active.json")
			if err := rootAtomicWrite(profile, []byte("saved-profile")); err != nil {
				t.Fatal(err)
			}
			if err := rootAppInstallBoot(home); err != nil {
				t.Fatal(err)
			}
			var err error
			if rollback {
				err = rootAppRestore(home, "unused", "unused")
			} else {
				err = rootAppUninstall(home)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(rootAppBootPath(home)); !os.IsNotExist(err) {
				t.Fatalf("startup script survived lifecycle cleanup: %v", err)
			}
			if saved, err := os.ReadFile(profile); err != nil || string(saved) != "saved-profile" {
				t.Fatalf("saved profile was changed: %q, %v", saved, err)
			}
		})
	}
}
