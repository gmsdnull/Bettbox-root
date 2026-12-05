//go:build bettboxd

package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"core/rootcontrol"
)

// App runtimes use the same daemon/configuration and firewall as the module,
// but never require a module directory or a root-manager installation command.
type rootAppProcess struct {
	PID        int    `json:"pid"`
	Executable string `json:"executable"`
	Start      string `json:"start"`
}

func rootAppPaths(home, executable, network string) error {
	release := filepath.Dir(executable)
	releases := filepath.Join(home, "app-runtime", "releases")
	if filepath.Dir(release) != releases || !rootcontrol.IsHex(filepath.Base(release), 16) ||
		filepath.Base(executable) != "bettboxd" || network != filepath.Join(release, "network.sh") {
		return errors.New("App runtime must use a private versioned release")
	}
	for _, p := range []string{releases, release, executable, network} {
		st, err := os.Lstat(p)
		if err != nil || st.Mode()&os.ModeSymlink != 0 || !rootPrivate(st) {
			return errors.New("App runtime paths must be private, owned files without symbolic links")
		}
		if (p == executable || p == network) && !st.Mode().IsRegular() {
			return errors.New("invalid App runtime file")
		}
	}
	return nil
}

func rootAppStartTime(stat string) string {
	end := strings.LastIndex(stat, ")")
	if end < 0 {
		return ""
	}
	fields := strings.Fields(stat[end+1:])
	if len(fields) < 20 {
		return ""
	}
	if _, err := strconv.ParseUint(fields[19], 10, 64); err != nil {
		return ""
	}
	return fields[19]
}

func rootAppIdentity(pid int) (rootAppProcess, error) {
	if pid <= 1 {
		return rootAppProcess{}, errors.New("invalid runtime pid")
	}
	proc := filepath.Join("/proc", strconv.Itoa(pid))
	executable, err := os.Readlink(filepath.Join(proc, "exe"))
	if err != nil {
		return rootAppProcess{}, err
	}
	stat, err := os.ReadFile(filepath.Join(proc, "stat"))
	if err != nil {
		return rootAppProcess{}, err
	}
	start := rootAppStartTime(string(stat))
	if start == "" {
		return rootAppProcess{}, errors.New("invalid runtime identity")
	}
	return rootAppProcess{pid, strings.TrimSuffix(executable, " (deleted)"), start}, nil
}

func rootAppReadProcess(home string) (rootAppProcess, bool) {
	raw, err := rootReadFile(filepath.Join(home, "run", "app-supervisor.json"), 4096)
	if err != nil {
		return rootAppProcess{}, false
	}
	var recorded rootAppProcess
	if json.Unmarshal(raw, &recorded) != nil {
		return recorded, false
	}
	actual, err := rootAppIdentity(recorded.PID)
	if err != nil || actual != recorded {
		return recorded, false
	}
	cmdline, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(recorded.PID), "cmdline"))
	if err != nil || !strings.Contains(string(cmdline), "\x00app-supervise\x00") {
		return recorded, false
	}
	return recorded, true
}

func rootAppStatus(home string) (*rootStatus, error) {
	token, err := rootToken(home, false, false)
	if err != nil {
		return nil, err
	}
	key, _ := hex.DecodeString(token)
	conn, err := net.DialTimeout("tcp4", rootcontrol.Addr, time.Second)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
	session, err := rootcontrol.Dial(conn, key, "status", json.RawMessage("null"))
	if err != nil {
		return nil, err
	}
	response, err := session.Receive()
	if err != nil {
		return nil, err
	}
	if !response.OK {
		return nil, response.Error
	}
	raw, err := json.Marshal(response.Data)
	if err != nil {
		return nil, err
	}
	var status rootStatus
	if err = json.Unmarshal(raw, &status); err != nil {
		return nil, err
	}
	return &status, nil
}

func rootAppStop(home string) error {
	if record, ok := rootAppReadProcess(home); ok {
		process, err := os.FindProcess(record.PID)
		if err != nil {
			return err
		}
		if err = process.Signal(syscall.SIGTERM); err != nil {
			return err
		}
		for i := 0; i < 100; i++ {
			if _, alive := rootAppReadProcess(home); !alive {
				return nil
			}
			time.Sleep(100 * time.Millisecond)
		}
		return errors.New("App supervisor did not stop; refusing to replace running files")
	}
	return nil
}

func rootAppLaunch(home, executable, network string) error {
	if _, ok := rootAppReadProcess(home); ok {
		if _, err := rootAppStatus(home); err == nil {
			return nil
		}
		return errors.New("App runtime is recovering; retry after its restart budget")
	}
	if _, err := rootAppStatus(home); err == nil {
		return errors.New("another Root runtime is active")
	}
	log, err := os.OpenFile(filepath.Join(home, "logs", "app-supervisor.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command(executable, "app-supervise", "--data-dir", home, "--network-script", network)
	cmd.Stdin = nil
	cmd.Stdout, cmd.Stderr = log, log
	rootAppDetach(cmd)
	if err = cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	for i := 0; i < 60; i++ {
		if _, ok := rootAppReadProcess(home); ok {
			if _, err := rootAppStatus(home); err == nil {
				return nil
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	_ = rootAppStop(home)
	return errors.New("App Root control service did not become ready")
}

func rootAppOwnerPresent(home string) bool {
	// disappears, rather than leaving an unmanageable privileged daemon behind.
	owner, err := rootReadFile(filepath.Join(home, "app-runtime", "owner"), 512)
	if err != nil {
		return false
	}
	fields := strings.Fields(string(owner))
	values := make(map[string]string, len(fields))
	for _, field := range fields {
		key, value, ok := strings.Cut(field, "=")
		if ok {
			values[key] = value
		}
	}
	uid, err := strconv.ParseUint(values["package_uid"], 10, 32)
	if err != nil || uid < 10000 || values["package"] == "" {
		return false
	}
	file, err := os.Open("/data/system/packages.list")
	if err != nil {
		return true
	}
	defer file.Close()
	return parseRootProcessPackages(file)[uint32(uid)] == values["package"]
}

func rootAppSupervise(home, executable, network string) error {
	unlock, err := rootProcessLock(filepath.Join(home, "run", "supervisor.lock"))
	if err != nil {
		return errors.New("another supervisor owns this Root runtime")
	}
	defer unlock()
	identity, err := rootAppIdentity(os.Getpid())
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(identity)
	recordPath := filepath.Join(home, "run", "app-supervisor.json")
	if err = rootAtomicWrite(recordPath, raw); err != nil {
		return err
	}
	defer os.Remove(recordPath)
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	rootAppIgnoreHangup()
	cleanup := func() error { return rootRuntimeFirewall(&rootDaemon{home: home, network: network}, "down") }
	if err = cleanup(); err != nil {
		return err
	}
	defer cleanup()
	pidfile := filepath.Join(home, "run", "daemon.pid")
	defer os.Remove(pidfile)
	attempt, delay := 0, time.Second
	for attempt < 4 && ctx.Err() == nil && rootAppOwnerPresent(home) {
		attempt++
		started := time.Now()
		log, openErr := os.OpenFile(filepath.Join(home, "logs", "daemon.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if openErr != nil {
			return openErr
		}
		// Rotate only while no child holds the log; cap growth across restarts.
		if stat, statErr := log.Stat(); statErr == nil && stat.Size() > 2<<20 {
			_ = log.Truncate(0)
		}
		child := exec.Command(executable, "serve", "--data-dir", home, "--network-script", network)
		child.Stdout, child.Stderr = log, log
		if err = child.Start(); err != nil {
			log.Close()
			return err
		}
		_ = rootAtomicWrite(pidfile, []byte(strconv.Itoa(child.Process.Pid)+"\n"))
		fmt.Fprintf(os.Stderr, "app supervisor: launch %d pid=%d\n", attempt, child.Process.Pid)
		done := make(chan error, 1)
		go func() { done <- child.Wait() }()
		ticker := time.NewTicker(5 * time.Second)
		waiting := true
		for waiting {
			select {
			case <-done:
				waiting = false
			case <-ticker.C:
				if !rootAppOwnerPresent(home) {
					cancel()
				}
			case <-ctx.Done():
				_ = child.Process.Signal(syscall.SIGTERM)
				select {
				case <-done:
				case <-time.After(8 * time.Second):
					_ = child.Process.Kill()
					<-done
				}
				waiting = false
			}
		}
		ticker.Stop()
		log.Close()
		_ = os.Remove(pidfile)
		if err = cleanup(); err != nil {
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		if time.Since(started) >= 2*time.Minute {
			attempt = 0
			delay = time.Second
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		delay *= 2
	}
	if ctx.Err() != nil || !rootAppOwnerPresent(home) {
		return nil
	}
	return errors.New("App daemon restart budget exhausted; capture removed")
}

func rootAppWriteActive(home, release string) error {
	if !rootcontrol.IsHex(release, 16) {
		return errors.New("invalid App runtime release")
	}
	return rootAtomicWrite(filepath.Join(home, "app-runtime", "active"), []byte(release+"\n"))
}

func rootAppInfo(home, executable string) error {
	active, err := rootReadFile(filepath.Join(home, "app-runtime", "active"), 80)
	if errors.Is(err, os.ErrNotExist) {
		fmt.Println("BETTBOX_APP_INFO:0|none|0|")
		return nil
	}
	if err != nil {
		return err
	}
	release := strings.TrimSpace(string(active))
	if !rootcontrol.IsHex(release, 16) || filepath.Dir(executable) != filepath.Join(home, "app-runtime", "releases", release) {
		fmt.Println("BETTBOX_APP_INFO:0|none|0|")
		return nil
	}
	_, running := rootAppReadProcess(home)
	if _, err = rootAppStatus(home); err != nil {
		running = false
	}
	flag := 0
	if running {
		flag = 1
	}
	fmt.Printf("BETTBOX_APP_INFO:1|%s|%d|%s\n", release, flag, rootCoreVersion)
	return nil
}

func rootAppRestore(home, executable, network string) error {
	if err := rootAppStop(home); err != nil {
		return err
	}
	raw, err := rootReadFile(filepath.Join(home, "app-runtime", "owner"), 1024)
	if err != nil {
		return err
	}
	values := make(map[string]string)
	for _, field := range strings.Fields(string(raw)) {
		key, value, ok := strings.Cut(field, "=")
		if ok {
			values[key] = value
		}
	}
	previous := values["previous_release"]
	if rootcontrol.IsHex(previous, 16) {
		old := filepath.Join(home, "app-runtime", "releases", previous)
		oldBin, oldNetwork := filepath.Join(old, "bettboxd"), filepath.Join(old, "network.sh")
		if err := rootAppPaths(home, oldBin, oldNetwork); err != nil {
			return errors.New("previous App runtime release is unavailable")
		}
		if err := rootAppWriteActive(home, previous); err != nil {
			return err
		}
		if err := rootAppLaunch(home, oldBin, oldNetwork); err != nil {
			return err
		}
		fmt.Println("BETTBOX_ROOT_RESTORED:1")
		return nil
	}
	if err := rootAppRemoveBoot(home); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(home, "app-runtime", "active"))
	_ = os.Remove(filepath.Join(home, "app-runtime", "owner"))
	fmt.Println("BETTBOX_ROOT_RESTORED:1")
	return nil
}

func rootAppUninstall(home string) error {
	if err := rootAppStop(home); err != nil {
		return err
	}
	if err := rootAppRemoveBoot(home); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(home, "app-runtime")); err != nil {
		return err
	}
	fmt.Println("BETTBOX_APP_STOPPED:1")
	return nil
}
func rootAppMain(verb, home, network string) error {
	if runtime.GOOS != "android" {
		return errors.New("App Root lifecycle is Android-only")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	if err = rootAppPaths(home, executable, network); err != nil {
		return err
	}
	if verb == "app-supervise" {
		return rootAppSupervise(home, executable, network)
	}
	if verb == "app-info" {
		return rootAppInfo(home, executable)
	}
	unlock, err := rootProcessLock(filepath.Join(home, "run", "app-manager.lock"))
	if err != nil {
		return errors.New("another App runtime operation is in progress")
	}
	defer unlock()
	switch verb {
	case "app-stop":
		return rootAppStop(home)
	case "app-restore":
		return rootAppRestore(home, executable, network)
	case "app-uninstall":
		return rootAppUninstall(home)
	default:
		if !rootAppOwnerPresent(home) {
			return errors.New("App Root owner is no longer installed")
		}
		if err := rootAppInstallBoot(home); err != nil {
			return fmt.Errorf("register App Root startup: %w", err)
		}
		if err := rootAppLaunch(home, executable, network); err != nil {
			return err
		}
		fmt.Println("BETTBOX_APP_RUNNING:1")
		return nil
	}
}
