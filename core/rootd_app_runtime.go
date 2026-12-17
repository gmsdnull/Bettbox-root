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

type rootAppProcessReadState uint8

const (
	rootAppProcessMissing rootAppProcessReadState = iota
	rootAppProcessInvalid
	rootAppProcessVerified
)

var (
	rootAppInspectProcess = inspectRootAppProcess
	rootAppSignalProcess  = signalRootAppProcess
	rootAppPidfdOpen      = openRootAppPidfd
	rootAppPidfdSignal    = sendRootAppPidfdSignal
	rootAppPidfdClose     = closeRootAppPidfd
	rootAppPidfdInspect   = inspectRootAppProcess
	rootAppLegacySignal   = signalRootAppPID
	rootAppAcquireLock    = rootProcessLock
	rootAppControlProbe   = probeRootAppControlPort
	rootAppNetworkCleanup = cleanupRootAppNetwork
	rootAppSleep          = time.Sleep
	rootAppPruneStatus    = func(home string) error {
		_, err := rootAppStatus(home)
		return err
	}
)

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

func inspectRootAppProcess(pid int) (rootAppProcess, []string, error) {
	identity, err := rootAppIdentity(pid)
	if err != nil {
		return rootAppProcess{}, nil, err
	}
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return rootAppProcess{}, nil, err
	}
	argv := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	if len(argv) == 0 || argv[0] == "" {
		return rootAppProcess{}, nil, errors.New("invalid runtime command line")
	}
	current, err := rootAppIdentity(pid)
	if err != nil || current != identity {
		return rootAppProcess{}, nil, errors.New("App Root process identity changed during inspection")
	}
	return identity, argv, nil
}

func signalRootAppProcess(expected rootAppProcess, expectedArgv []string, signal syscall.Signal) error {
	pidfd, err := rootAppPidfdOpen(expected.PID)
	if err != nil {
		if errors.Is(err, syscall.ENOSYS) {
			// Android kernels predating pidfd support cannot bind a signal to a
			// process handle. Recheck the full process identity immediately before
			// the legacy PID signal. A very small PID-reuse race remains between
			// this check and kill(2), but this keeps stop/uninstall usable there.
			actual, argv, inspectErr := rootAppPidfdInspect(expected.PID)
			if inspectErr != nil {
				return inspectErr
			}
			if actual != expected || !rootAppArgsEqual(argv, expectedArgv) {
				return errors.New("App Root process identity changed before legacy signal")
			}
			return rootAppLegacySignal(expected.PID, signal)
		}
		return fmt.Errorf("open App Root process pidfd: %w", err)
	}
	defer rootAppPidfdClose(pidfd)

	// Opening the pidfd pins the process identity across PID reuse. Verify the
	// pinned PID still names the expected executable/start time before sending;
	// if it exited and the number was recycled before pidfd_open, fail closed.
	actual, argv, err := rootAppPidfdInspect(expected.PID)
	if err != nil {
		return err
	}
	if actual != expected || !rootAppArgsEqual(argv, expectedArgv) {
		return errors.New("App Root process identity changed before pidfd signal")
	}
	return rootAppPidfdSignal(pidfd, signal)
}

func signalRootAppPID(pid int, signal syscall.Signal) error {
	process, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return process.Signal(signal)
}

func rootAppExpectedArgs(executable, verb, home, network string) []string {
	return []string{executable, verb, "--data-dir", home, "--network-script", network}
}

func rootAppArgsEqual(actual, expected []string) bool {
	if len(actual) != len(expected) {
		return false
	}
	for i := range expected {
		if actual[i] != expected[i] {
			return false
		}
	}
	return true
}

func rootAppExecutablePaths(home, executable string) (string, error) {
	if !filepath.IsAbs(executable) {
		return "", errors.New("App runtime executable path is not absolute")
	}
	network := filepath.Join(filepath.Dir(executable), "network.sh")
	if err := rootAppPaths(home, executable, network); err != nil {
		return "", err
	}
	return network, nil
}

func rootAppReadOwnedFile(path string, max int64) ([]byte, error) {
	raw, err := rootReadFile(path, max)
	if err != nil {
		return nil, err
	}
	st, err := os.Lstat(path)
	if err != nil || !rootPrivate(st) {
		return nil, errors.New("unsafe App runtime process record")
	}
	return raw, nil
}

func rootAppReadSupervisor(home string) (rootAppProcess, string, rootAppProcessReadState) {
	raw, err := rootAppReadOwnedFile(filepath.Join(home, "run", "app-supervisor.json"), 4096)
	if errors.Is(err, os.ErrNotExist) {
		return rootAppProcess{}, "", rootAppProcessMissing
	}
	if err != nil {
		return rootAppProcess{}, "", rootAppProcessInvalid
	}
	var recorded rootAppProcess
	if json.Unmarshal(raw, &recorded) != nil || recorded.PID <= 1 || recorded.Start == "" {
		return recorded, "", rootAppProcessInvalid
	}
	network, err := rootAppExecutablePaths(home, recorded.Executable)
	if err != nil {
		return recorded, "", rootAppProcessInvalid
	}
	actual, argv, err := rootAppInspectProcess(recorded.PID)
	if err != nil || actual != recorded || !rootAppArgsEqual(argv, rootAppExpectedArgs(recorded.Executable, "app-supervise", home, network)) {
		return recorded, network, rootAppProcessInvalid
	}
	return recorded, network, rootAppProcessVerified
}

func rootAppReadProcess(home string) (rootAppProcess, bool) {
	process, _, state := rootAppReadSupervisor(home)
	return process, state == rootAppProcessVerified
}

func rootAppReadDaemon(home string) (rootAppProcess, string, rootAppProcessReadState, error) {
	path := filepath.Join(home, "run", "daemon.pid")
	raw, err := rootAppReadOwnedFile(path, 64)
	if errors.Is(err, os.ErrNotExist) {
		return rootAppProcess{}, "", rootAppProcessMissing, nil
	}
	if err != nil {
		return rootAppProcess{}, "", rootAppProcessInvalid, err
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return rootAppProcess{}, "", rootAppProcessInvalid, errors.New("invalid App daemon pid record")
	}
	for _, c := range text {
		if c < '0' || c > '9' {
			return rootAppProcess{}, "", rootAppProcessInvalid, errors.New("invalid App daemon pid record")
		}
	}
	pid, err := strconv.Atoi(text)
	if err != nil || pid <= 1 {
		return rootAppProcess{}, "", rootAppProcessInvalid, errors.New("invalid App daemon pid record")
	}
	actual, argv, err := rootAppInspectProcess(pid)
	if errors.Is(err, os.ErrNotExist) {
		return rootAppProcess{}, "", rootAppProcessMissing, nil
	}
	if err != nil {
		return rootAppProcess{}, "", rootAppProcessInvalid, err
	}
	network, err := rootAppExecutablePaths(home, actual.Executable)
	if err != nil || !rootAppArgsEqual(argv, rootAppExpectedArgs(actual.Executable, "serve", home, network)) {
		return actual, network, rootAppProcessInvalid, errors.New("daemon pid does not identify an App Root release process")
	}
	return actual, network, rootAppProcessVerified, nil
}

func probeRootAppControlPort() bool {
	conn, err := net.DialTimeout("tcp4", rootcontrol.Addr, 250*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func cleanupRootAppNetwork(home, network string) error {
	return rootRuntimeFirewall(&rootDaemon{home: home, network: network}, "down")
}

func rootAppCleanupNetworkWithFallback(home, network, fallback string) error {
	if err := rootAppNetworkCleanup(home, network); err == nil {
		return nil
	} else if fallback == "" || fallback == network {
		return err
	} else if fallbackErr := rootAppNetworkCleanup(home, fallback); fallbackErr != nil {
		return fmt.Errorf("primary cleanup failed: %v; fallback cleanup failed: %w", err, fallbackErr)
	}
	return nil
}

func rootAppSignalExactProcess(expected rootAppProcess, argv []string, signal syscall.Signal) error {
	actual, actualArgv, err := rootAppInspectProcess(expected.PID)
	if err != nil || actual != expected || !rootAppArgsEqual(actualArgv, argv) {
		return errors.New("App Root process identity changed before signal")
	}
	return rootAppSignalProcess(expected, argv, signal)
}

func rootAppProcessStillMatches(expected rootAppProcess, argv []string) (bool, error) {
	actual, actualArgv, err := rootAppInspectProcess(expected.PID)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return actual == expected && rootAppArgsEqual(actualArgv, argv), nil
}

func rootAppWaitProcessExit(expected rootAppProcess, argv []string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		alive, err := rootAppProcessStillMatches(expected, argv)
		if err != nil {
			return err
		}
		if !alive {
			return nil
		}
		if !time.Now().Before(deadline) {
			return errors.New("App Root process did not stop")
		}
		rootAppSleep(100 * time.Millisecond)
	}
}

func rootAppStopExactProcess(process rootAppProcess, argv []string) error {
	if err := rootAppSignalExactProcess(process, argv, syscall.SIGTERM); err != nil {
		alive, checkErr := rootAppProcessStillMatches(process, argv)
		if checkErr != nil {
			return checkErr
		}
		if !alive {
			return nil
		}
		return err
	}
	if err := rootAppWaitProcessExit(process, argv, 8*time.Second); err == nil {
		return nil
	}
	// Re-read the exact executable, start time and argv before escalation; never
	// deliver SIGKILL to a PID that has been reused by another process.
	if err := rootAppSignalExactProcess(process, argv, syscall.SIGKILL); err != nil {
		return err
	}
	return rootAppWaitProcessExit(process, argv, 2*time.Second)
}

func rootAppAcquireSupervisor(home string) (func(), error) {
	return rootAppAcquireLock(filepath.Join(home, "run", "supervisor.lock"))
}

func rootAppWaitSupervisorExit(home string, expected rootAppProcess, argv []string, timeout time.Duration) (func(), error) {
	deadline := time.Now().Add(timeout)
	for {
		unlock, err := rootAppAcquireSupervisor(home)
		if err == nil {
			return unlock, nil
		}
		if !time.Now().Before(deadline) {
			return nil, errors.New("App supervisor lock remained busy after stop")
		}
		// Keep checking the recorded identity while cleanup runs; an unrelated
		// process taking over the PID is never signalled.
		if _, checkErr := rootAppProcessStillMatches(expected, argv); checkErr != nil {
			return nil, checkErr
		}
		rootAppSleep(100 * time.Millisecond)
	}
}

func rootAppNetworkOwnerExists(home string) (bool, error) {
	path := filepath.Join(home, "run", "network.owner")
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !st.Mode().IsRegular() || !rootPrivate(st) {
		return false, errors.New("unsafe Root network ownership marker")
	}
	return true, nil
}

func rootAppResolveNetwork(home string, candidates ...string) (string, error) {
	for _, network := range candidates {
		if network == "" {
			continue
		}
		executable := filepath.Join(filepath.Dir(network), "bettboxd")
		if resolved, err := rootAppExecutablePaths(home, executable); err == nil && resolved == network {
			return network, nil
		}
	}
	active, err := rootReadFile(filepath.Join(home, "app-runtime", "active"), 80)
	if err == nil {
		release := strings.TrimSpace(string(active))
		if rootcontrol.IsHex(release, 16) {
			executable := filepath.Join(home, "app-runtime", "releases", release, "bettboxd")
			if network, pathErr := rootAppExecutablePaths(home, executable); pathErr == nil {
				return network, nil
			}
		}
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", errors.New("cannot read App Root active release")
	}
	return "", errors.New("App Root network cleanup script is unavailable")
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

func rootAppStop(home string, fallbackNetwork ...string) error {
	record, supervisorNetwork, supervisorState := rootAppReadSupervisor(home)
	var unlockSupervisor func()
	if supervisorState == rootAppProcessVerified {
		argv := rootAppExpectedArgs(record.Executable, "app-supervise", home, supervisorNetwork)
		if err := rootAppSignalExactProcess(record, argv, syscall.SIGTERM); err != nil {
			// SIGTERM may race normal exit. Continue only after the supervisor's
			// advisory lock proves that its cleanup has completed.
			unlock, lockErr := rootAppAcquireSupervisor(home)
			if lockErr != nil {
				return errors.New("cannot safely stop the App supervisor")
			}
			unlockSupervisor = unlock
		} else {
			unlock, waitErr := rootAppWaitSupervisorExit(home, record, argv, 10*time.Second)
			if waitErr != nil {
				// Escalation is allowed only while the PID still has the recorded
				// executable, start time and exact app-supervise argv.
				if killErr := rootAppSignalExactProcess(record, argv, syscall.SIGKILL); killErr != nil {
					return errors.New("App supervisor did not stop; refusing to alter Root runtime files")
				}
				unlock, waitErr = rootAppWaitSupervisorExit(home, record, argv, 3*time.Second)
			}
			if waitErr != nil {
				return errors.New("App supervisor did not stop; refusing to alter Root runtime files")
			}
			unlockSupervisor = unlock
		}
	} else {
		// A missing or corrupt PID record is not proof of absence. If the lock is
		// busy, a live supervisor may have lost its record; preserve its files.
		unlock, err := rootAppAcquireSupervisor(home)
		if err != nil {
			return errors.New("cannot verify the App supervisor; refusing to alter Root runtime files")
		}
		unlockSupervisor = unlock
	}
	defer unlockSupervisor()

	daemon, daemonNetwork, daemonState, err := rootAppReadDaemon(home)
	if err != nil || daemonState == rootAppProcessInvalid {
		return errors.New("cannot safely identify the App daemon; refusing Root network cleanup")
	}
	if daemonState == rootAppProcessVerified {
		argv := rootAppExpectedArgs(daemon.Executable, "serve", home, daemonNetwork)
		if err := rootAppStopExactProcess(daemon, argv); err != nil {
			return errors.New("orphan App daemon did not stop; refusing Root network cleanup")
		}
	}
	// The control-port probe alone is racy: another Root daemon can acquire
	// this data directory after the probe and before network.sh removes capture.
	// The daemon holds this lock for its full lifetime, so keep it through both
	// the probe and network cleanup to prevent a same-home runtime from starting.
	unlockDaemon, err := rootAppAcquireLock(filepath.Join(home, "run", "daemon.lock"))
	if err != nil {
		return errors.New("another Root runtime is active; refusing App cleanup")
	}
	defer unlockDaemon()

	// The loopback control port is shared with module/Root runtimes. Never run
	// App network cleanup while any daemon still owns it, including a runtime
	// whose PID file or executable cannot be verified as this App's release.
	if rootAppControlProbe() {
		return errors.New("another Root runtime is active; refusing App cleanup")
	}

	ownerExists, err := rootAppNetworkOwnerExists(home)
	if err != nil {
		return err
	}
	// Losing every process/owner record does not prove capture is absent. The
	// lifecycle caller provides its verified script so it can probe for orphaned
	// rules even when there is no remaining record to select a release from.
	if ownerExists || supervisorNetwork != "" || daemonNetwork != "" || firstRootAppNetwork(fallbackNetwork) != "" {
		network, err := rootAppResolveNetwork(home, daemonNetwork, supervisorNetwork)
		if err != nil {
			network, err = rootAppResolveNetwork(home, firstRootAppNetwork(fallbackNetwork))
		}
		if err != nil {
			return err
		}
		fallback := ""
		if candidate, fallbackErr := rootAppResolveNetwork(home, firstRootAppNetwork(fallbackNetwork)); fallbackErr == nil {
			fallback = candidate
		}
		if err := rootAppCleanupNetworkWithFallback(home, network, fallback); err != nil {
			return fmt.Errorf("App Root network cleanup failed: %w", err)
		}
		if remains, err := rootAppNetworkOwnerExists(home); err != nil || remains {
			return errors.New("App Root network cleanup was not confirmed; runtime files were preserved")
		}
	}
	return nil
}

func firstRootAppNetwork(networks []string) string {
	if len(networks) == 0 {
		return ""
	}
	return networks[0]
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
	_ = rootAppStop(home, network)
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

func rootAppActiveRelease(home string) (string, bool, error) {
	active, err := rootReadFile(filepath.Join(home, "app-runtime", "active"), 80)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", true, fmt.Errorf("cannot read App Root active release: %w", err)
	}
	release := strings.TrimSuffix(string(active), "\n")
	if len(active) != 33 || string(active) != release+"\n" || !rootcontrol.IsHex(release, 16) {
		return "", true, errors.New("invalid App Root active release")
	}
	return release, true, nil
}

func rootAppResolveActiveRelease(home, executable string) (string, bool, error) {
	release, installed, err := rootAppActiveRelease(home)
	if err != nil || !installed {
		return release, installed, err
	}
	releaseDir := filepath.Join(home, "app-runtime", "releases", release)
	if filepath.Dir(executable) != releaseDir {
		return "", true, errors.New("App Root active release does not match the running executable")
	}
	if err := rootAppPaths(home, executable, filepath.Join(releaseDir, "network.sh")); err != nil {
		return "", true, fmt.Errorf("App Root active release files are unavailable: %w", err)
	}
	return release, true, nil
}

func rootAppInfo(home, executable string) error {
	release, installed, err := rootAppResolveActiveRelease(home, executable)
	if err != nil {
		return err
	}
	if !installed {
		fmt.Println("BETTBOX_APP_INFO:0|none|0|")
		return nil
	}
	_, running := rootAppReadProcess(home)
	if _, err := rootAppStatus(home); err != nil {
		running = false
	}
	flag := 0
	if running {
		flag = 1
	}
	fmt.Printf("BETTBOX_APP_INFO:1|%s|%d|%s\n", release, flag, rootCoreVersion)
	return nil
}

func rootAppPreviousRelease(home string) (string, error) {
	ownerPath := filepath.Join(home, "app-runtime", "owner")
	raw, err := rootAppReadOwnedFile(ownerPath, 1024)
	if err != nil {
		return "", fmt.Errorf("cannot read App Root owner: %w", err)
	}

	previous := ""
	found := false
	for _, line := range strings.Split(string(raw), "\n") {
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return "", errors.New("invalid App Root owner record")
		}
		if key != "previous_release" {
			continue
		}
		if found {
			return "", errors.New("duplicate App Root previous release record")
		}
		found = true
		previous = value
	}
	if !found {
		return "", errors.New("App Root owner has no previous release record")
	}
	if previous != "" && !rootcontrol.IsHex(previous, 16) {
		return "", errors.New("invalid App Root previous release")
	}
	return previous, nil
}

// rootAppPrune is dispatched only inside rootAppWithManagerLock. Keeping the
// guard in rootAppMain serializes cleanup with App Root lifecycle operations.
func rootAppPrune(home, executable string) error {
	active, installed, err := rootAppResolveActiveRelease(home, executable)
	if err != nil {
		return fmt.Errorf("cannot verify active App Root release: %w", err)
	}
	if !installed || active != filepath.Base(filepath.Dir(executable)) {
		return errors.New("App Root prune caller is not the active release")
	}

	supervisor, _, state := rootAppReadSupervisor(home)
	if state != rootAppProcessVerified || supervisor.Executable != executable {
		return errors.New("App Root supervisor is not healthy for the active release")
	}
	if err := rootAppPruneStatus(home); err != nil {
		return fmt.Errorf("App Root control service is not healthy: %w", err)
	}
	if !rootAppOwnerPresent(home) {
		return errors.New("App Root owner is no longer installed")
	}

	previous, err := rootAppPreviousRelease(home)
	if err != nil {
		return err
	}

	releases := filepath.Join(home, "app-runtime", "releases")
	entries, err := os.ReadDir(releases)
	if err != nil {
		return fmt.Errorf("cannot list App Root releases: %w", err)
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if name == active || name == previous || !rootcontrol.IsHex(name, 16) {
			continue
		}
		path := filepath.Join(releases, name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("cannot inspect inactive App Root release %q: %w", name, err)
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !rootPrivate(info) {
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			return fmt.Errorf("cannot remove inactive App Root release %q: %w", name, err)
		}
		removed++
	}
	fmt.Printf("BETTBOX_APP_PRUNED:%d\n", removed)
	return nil
}

func rootAppRestore(home, executable, network string) error {
	if err := rootAppStop(home, network); err != nil {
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
	if err := rootAppClearFailedInstallState(home); err != nil {
		return err
	}
	fmt.Println("BETTBOX_ROOT_RESTORED:1")
	return nil
}

func rootAppClearFailedInstallState(home string) error {
	if err := rootAppRemoveIfExists(filepath.Join(home, "app-runtime", "active")); err != nil {
		return fmt.Errorf("remove failed App Root active release: %w", err)
	}
	if err := rootAppRemoveIfExists(filepath.Join(home, "app-runtime", "owner")); err != nil {
		return fmt.Errorf("remove failed App Root owner: %w", err)
	}
	return nil
}

func rootAppRemoveIfExists(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func rootAppUninstall(home string, fallbackNetwork ...string) error {
	if err := rootAppStop(home, fallbackNetwork...); err != nil {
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
	return rootAppWithManagerLock(home, func() error {
		switch verb {
		case "app-stop":
			return rootAppStop(home, network)
		case "app-restore":
			return rootAppRestore(home, executable, network)
		case "app-uninstall":
			return rootAppUninstall(home, network)
		case "app-prune":
			return rootAppPrune(home, executable)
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
	})
}

func rootAppWithManagerLock(home string, operation func() error) error {
	unlock, err := rootAppAcquireLock(filepath.Join(home, "run", "app-manager.lock"))
	if err != nil {
		return errors.New("another App runtime operation is in progress")
	}
	defer unlock()
	return operation()
}
