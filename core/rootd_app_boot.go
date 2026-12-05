//go:build bettboxd

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// General root-manager startup script; this is not a module installation.
const rootAppBootName = "bettbox-app-root.sh"

func rootAppBootPath(home string) string {
	return filepath.Join(filepath.Dir(home), "service.d", rootAppBootName)
}

func rootAppBootHeader(home string) string {
	quoted := "'" + strings.ReplaceAll(home, "'", "'\"'\"'") + "'"
	return "#!/system/bin/sh\n# Bettbox App Root boot hook\nROOT_HOME=" + quoted + "\n"
}

func rootAppBootScript(home string) []byte {
	return []byte(rootAppBootHeader(home) + `PATH=/system/bin:/system/xbin
export PATH
umask 077
[ "$(id -u)" = 0 ] || exit 126
[ -d "$ROOT_HOME/logs" ] || exit 0
(
    # Never hold up the root manager's startup sequence.
    wait_count=0
    until [ "$(getprop sys.boot_completed)" = 1 ]; do
        wait_count=$((wait_count + 1))
        [ "$wait_count" -lt 120 ] || exit 1
        sleep 2
    done
    attempt=0
    while [ "$attempt" -lt 6 ]; do
        [ -f "$ROOT_HOME/app-runtime/owner" ] && [ ! -L "$ROOT_HOME/app-runtime/owner" ] || exit 0
        [ -f "$ROOT_HOME/app-runtime/active" ] && [ ! -L "$ROOT_HOME/app-runtime/active" ] || exit 0
        release=$(cat "$ROOT_HOME/app-runtime/active") || exit 1
        [ "${#release}" = 32 ] || exit 1
        case "$release" in *[!0-9a-f]*) exit 1 ;; esac
        runtime="$ROOT_HOME/app-runtime/releases/$release"
        echo "boot: requesting App Root release $release"
        if "$runtime/bettboxd" app-run --data-dir "$ROOT_HOME" --network-script "$runtime/network.sh"; then
            echo "boot: App Root control service ready"
            exit 0
        fi
        attempt=$((attempt + 1))
        [ "$attempt" -lt 6 ] && sleep 5
    done
    exit 1
) </dev/null >>"$ROOT_HOME/logs/app-boot.log" 2>&1 &
`)
}

func rootAppCheckBootDir(home string, create bool) error {
	dir := filepath.Dir(rootAppBootPath(home))
	parent, err := os.Lstat(filepath.Dir(dir))
	if err != nil {
		return err
	}
	if !parent.IsDir() || !rootBootTrusted(parent) {
		return errors.New("unsafe App Root startup parent")
	}
	if create {
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() || !rootBootTrusted(st) {
		return errors.New("unsafe App Root startup directory")
	}
	return nil
}

func rootAppReadBootHook(home string) ([]byte, error) {
	path := rootAppBootPath(home)
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || !rootBootTrusted(st) || st.Size() > 16<<10 {
		return nil, errors.New("unsafe App Root startup script")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(raw, []byte(rootAppBootHeader(home))) {
		return nil, errors.New("App Root startup path belongs to another script")
	}
	return raw, nil
}

func rootAppInstallBoot(home string) error {
	if err := rootAppCheckBootDir(home, true); err != nil {
		return err
	}
	script := rootAppBootScript(home)
	raw, err := rootAppReadBootHook(home)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	path := rootAppBootPath(home)
	if bytes.Equal(raw, script) {
		return os.Chmod(path, 0700)
	}
	// Publish the complete script with executable permissions in one rename.
	f, err := os.CreateTemp(filepath.Dir(path), ".bettbox-boot-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0700); err == nil {
		_, err = f.Write(script)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func rootAppRemoveBoot(home string) error {
	if err := rootAppCheckBootDir(home, false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if _, err := rootAppReadBootHook(home); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return os.Remove(rootAppBootPath(home))
}
