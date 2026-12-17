//go:build bettboxd

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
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

func TestRootAppClearFailedInstallStatePropagatesRemovalErrors(t *testing.T) {
	home := t.TempDir()
	appRuntime := filepath.Join(home, "app-runtime")
	if err := os.MkdirAll(appRuntime, 0700); err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(appRuntime, "active")
	if err := os.Mkdir(active, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(active, "preserve"), []byte("state"), 0600); err != nil {
		t.Fatal(err)
	}
	owner := filepath.Join(appRuntime, "owner")
	if err := os.WriteFile(owner, []byte("owner"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := rootAppClearFailedInstallState(home); err == nil {
		t.Fatal("failed active-file removal was reported as restored")
	}
	if _, err := os.Stat(owner); err != nil {
		t.Fatalf("owner state changed after active removal failed: %v", err)
	}
}

func TestRootAppCleanupRetriesWithVerifiedFallbackScript(t *testing.T) {
	oldCleanup := rootAppNetworkCleanup
	t.Cleanup(func() { rootAppNetworkCleanup = oldCleanup })
	var calls []string
	rootAppNetworkCleanup = func(_, network string) error {
		calls = append(calls, network)
		if network == "old-network.sh" {
			return errors.New("old script is damaged")
		}
		return nil
	}
	if err := rootAppCleanupNetworkWithFallback(t.TempDir(), "old-network.sh", "verified-new-network.sh"); err != nil {
		t.Fatalf("fallback cleanup failed: %v", err)
	}
	if len(calls) != 2 || calls[0] != "old-network.sh" || calls[1] != "verified-new-network.sh" {
		t.Fatalf("cleanup calls = %v", calls)
	}
}

func TestRootAppLifecycleCommandsAcceptNetworkScript(t *testing.T) {
	for _, verb := range []string{
		"serve", "app-run", "app-stop", "app-supervise", "app-info", "app-restore", "app-uninstall", "app-prune",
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

func TestRootAppManagerOperationRunsWhileManagerLockIsHeld(t *testing.T) {
	home := rootAppBootTestHome(t)
	oldAcquire := rootAppAcquireLock
	lockHeld := false
	rootAppAcquireLock = func(path string) (func(), error) {
		if filepath.Base(path) != "app-manager.lock" {
			return nil, fmt.Errorf("unexpected lock path: %s", path)
		}
		lockHeld = true
		return func() { lockHeld = false }, nil
	}
	t.Cleanup(func() { rootAppAcquireLock = oldAcquire })

	called := false
	if err := rootAppWithManagerLock(home, func() error {
		if !lockHeld {
			return errors.New("operation ran without the App manager lock")
		}
		called = true
		return nil
	}); err != nil {
		t.Fatalf("run App manager operation: %v", err)
	}
	if !called || lockHeld {
		t.Fatalf("operation called=%t, lock still held=%t after completion", called, lockHeld)
	}
}

func TestRootAppManagerOperationDoesNotRunWhenLockIsBusy(t *testing.T) {
	home := rootAppBootTestHome(t)
	oldAcquire := rootAppAcquireLock
	rootAppAcquireLock = func(path string) (func(), error) {
		if filepath.Base(path) != "app-manager.lock" {
			return nil, fmt.Errorf("unexpected lock path: %s", path)
		}
		return nil, errors.New("busy")
	}
	t.Cleanup(func() { rootAppAcquireLock = oldAcquire })

	called := false
	err := rootAppWithManagerLock(home, func() error {
		called = true
		return nil
	})
	if err == nil || called {
		t.Fatalf("busy manager lock error=%v, operation called=%t", err, called)
	}
}

func TestRootMainDispatchesAppPruneLifecycleVerb(t *testing.T) {
	home := t.TempDir()
	err := rootMain([]string{
		"app-prune", "--data-dir", home,
		"--network-script", filepath.Join(home, "network.sh"),
	})
	if err == nil || !strings.Contains(err.Error(), "Android-only") {
		t.Fatalf("app-prune dispatch error = %v, want Android-only platform guard", err)
	}
}

func rootAppPruneFixture(t *testing.T, previous string) (home, executable string, state *rootAppRuntimeTestSeams) {
	t.Helper()
	var network string
	home, executable, network = rootAppRuntimeTestFixture(t)
	owner := fmt.Sprintf("package=com.appshub.bettbox.debug\npackage_uid=10001\nprevious_release=%s\n", previous)
	if err := rootAtomicWrite(filepath.Join(home, "app-runtime", "owner"), []byte(owner)); err != nil {
		t.Fatal(err)
	}
	supervisor := rootAppProcess{PID: 11, Executable: executable, Start: "123"}
	raw, err := json.Marshal(supervisor)
	if err != nil {
		t.Fatal(err)
	}
	if err := rootAtomicWrite(filepath.Join(home, "run", "app-supervisor.json"), raw); err != nil {
		t.Fatal(err)
	}
	state = &rootAppRuntimeTestSeams{
		processes: map[int]rootAppRuntimeTestProcess{
			11: {
				identity: supervisor,
				argv:     rootAppExpectedArgs(executable, "app-supervise", home, network),
			},
		},
	}
	installRootAppRuntimeTestSeams(t, state)
	oldStatus := rootAppPruneStatus
	rootAppPruneStatus = func(string) error { return nil }
	t.Cleanup(func() { rootAppPruneStatus = oldStatus })
	return home, executable, state
}

func addRootAppPruneRelease(t *testing.T, home, release string) string {
	t.Helper()
	dir := filepath.Join(home, "app-runtime", "releases", release)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bettboxd", "network.sh"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("test"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestRootAppPruneKeepsActiveAndPreviousAndRemovesOnlyOldReleaseDirectories(t *testing.T) {
	previous := strings.Repeat("b", 32)
	old := strings.Repeat("c", 32)
	home, executable, _ := rootAppPruneFixture(t, previous)
	previousDir := addRootAppPruneRelease(t, home, previous)
	oldDir := addRootAppPruneRelease(t, home, old)
	invalidDir := addRootAppPruneRelease(t, home, "manual-backup")
	uppercaseDir := addRootAppPruneRelease(t, home, strings.Repeat("E", 32))
	filePath := filepath.Join(home, "app-runtime", "releases", strings.Repeat("f", 32))
	if err := os.WriteFile(filePath, []byte("not a release directory"), 0600); err != nil {
		t.Fatal(err)
	}

	outside := t.TempDir()
	symlinkName := strings.Repeat("d", 32)
	symlinkPath := filepath.Join(home, "app-runtime", "releases", symlinkName)
	if err := os.Symlink(outside, symlinkPath); err != nil {
		t.Logf("symlinks unavailable; skipping symlink retention assertion: %v", err)
		symlinkPath = ""
	}

	if err := rootAppPrune(home, executable); err != nil {
		t.Fatalf("prune inactive releases: %v", err)
	}
	for _, kept := range []string{filepath.Dir(executable), previousDir, invalidDir, uppercaseDir, filePath} {
		if _, err := os.Lstat(kept); err != nil {
			t.Errorf("preserved release path %q: %v", kept, err)
		}
	}
	if _, err := os.Lstat(oldDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("inactive release still exists: stat err=%v", err)
	}
	if symlinkPath != "" {
		info, err := os.Lstat(symlinkPath)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("symlink release should be left untouched: info=%v err=%v", info, err)
		}
		if _, err := os.Stat(outside); err != nil {
			t.Errorf("symlink target was modified: %v", err)
		}
	}
}

func TestRootAppPruneRequiresHealthyActiveSupervisorAndControlService(t *testing.T) {
	t.Run("caller must be active", func(t *testing.T) {
		home, _, _ := rootAppPruneFixture(t, "")
		other := strings.Repeat("e", 32)
		otherExe := filepath.Join(addRootAppPruneRelease(t, home, other), "bettboxd")
		oldDir := addRootAppPruneRelease(t, home, strings.Repeat("c", 32))
		if err := rootAppPrune(home, otherExe); err == nil {
			t.Fatal("prune accepted a caller release that is not active")
		}
		if _, err := os.Stat(oldDir); err != nil {
			t.Fatalf("inactive release removed after active mismatch: %v", err)
		}
	})

	t.Run("supervisor must match active release", func(t *testing.T) {
		home, executable, _ := rootAppRuntimeTestFixture(t)
		oldDir := addRootAppPruneRelease(t, home, strings.Repeat("c", 32))
		if err := rootAppPrune(home, executable); err == nil {
			t.Fatal("prune accepted a missing supervisor record")
		}
		if _, err := os.Stat(oldDir); err != nil {
			t.Fatalf("inactive release removed without a healthy supervisor: %v", err)
		}
	})

	t.Run("control service must be healthy", func(t *testing.T) {
		home, executable, _ := rootAppPruneFixture(t, "")
		oldDir := addRootAppPruneRelease(t, home, strings.Repeat("c", 32))
		oldStatus := rootAppPruneStatus
		rootAppPruneStatus = func(string) error { return errors.New("control offline") }
		t.Cleanup(func() { rootAppPruneStatus = oldStatus })
		if err := rootAppPrune(home, executable); err == nil {
			t.Fatal("prune accepted an unhealthy control service")
		}
		if _, err := os.Stat(oldDir); err != nil {
			t.Fatalf("inactive release removed while control service was unhealthy: %v", err)
		}
	})
}

func TestRootAppPruneRejectsInvalidPreviousReleaseWithoutDeletingAnything(t *testing.T) {
	for _, previous := range []string{strings.Repeat("B", 32), strings.Repeat("b", 31), "../" + strings.Repeat("b", 29)} {
		t.Run(previous, func(t *testing.T) {
			home, executable, _ := rootAppPruneFixture(t, previous)
			oldDir := addRootAppPruneRelease(t, home, strings.Repeat("c", 32))
			if err := rootAppPrune(home, executable); err == nil {
				t.Fatalf("prune accepted invalid previous release %q", previous)
			}
			if _, err := os.Stat(oldDir); err != nil {
				t.Fatalf("inactive release removed after invalid owner state: %v", err)
			}
		})
	}
}

func TestRootAppPruneParsesPreviousReleaseAsAnExactUniqueOwnerField(t *testing.T) {
	previous := strings.Repeat("b", 32)
	for _, record := range []string{
		"package=com.appshub.bettbox.debug\npackage_uid=10001\n",
		"package=com.appshub.bettbox.debug\npackage_uid=10001\nprevious_release= " + previous + "\n",
		"package=com.appshub.bettbox.debug\npackage_uid=10001\nprevious_release=" + previous + "\nprevious_release=\n",
	} {
		t.Run(record, func(t *testing.T) {
			home, executable, _ := rootAppPruneFixture(t, "")
			if err := rootAtomicWrite(filepath.Join(home, "app-runtime", "owner"), []byte(record)); err != nil {
				t.Fatal(err)
			}
			oldDir := addRootAppPruneRelease(t, home, strings.Repeat("c", 32))
			if err := rootAppPrune(home, executable); err == nil {
				t.Fatalf("prune accepted ambiguous previous-release record %q", record)
			}
			if _, err := os.Stat(oldDir); err != nil {
				t.Fatalf("inactive release removed after ambiguous owner state: %v", err)
			}
		})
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

func TestRootAppActiveReleaseDistinguishesAbsentFromCorrupt(t *testing.T) {
	home := rootAppBootTestHome(t)

	release, installed, err := rootAppActiveRelease(home)
	if err != nil || installed || release != "" {
		t.Fatalf("missing active state = (%q, %v, %v), want uninstalled", release, installed, err)
	}

	activePath := filepath.Join(home, "app-runtime", "active")
	if err := os.MkdirAll(filepath.Dir(activePath), 0700); err != nil {
		t.Fatal(err)
	}
	for _, contents := range [][]byte{
		[]byte("not-a-release\n"),
		[]byte(strings.Repeat("a", 32)), // The active protocol writes exactly one trailing newline.
		[]byte(strings.Repeat("a", 32) + "\n\n"),
	} {
		if err := os.WriteFile(activePath, contents, 0600); err != nil {
			t.Fatal(err)
		}
		release, installed, err = rootAppActiveRelease(home)
		if err == nil || !installed || release != "" {
			t.Errorf("corrupt active state %q = (%q, %v, %v), want installed-but-invalid", contents, release, installed, err)
		}
	}
}

func TestRootAppResolveActiveReleaseFailsClosedForMissingOrMismatchedFiles(t *testing.T) {
	home := rootAppBootTestHome(t)
	release := strings.Repeat("a", 32)
	releaseDir := filepath.Join(home, "app-runtime", "releases", release)
	activePath := filepath.Join(home, "app-runtime", "active")
	if err := os.MkdirAll(filepath.Dir(activePath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := rootAtomicWrite(activePath, []byte(release+"\n")); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(releaseDir, "bettboxd")
	if _, installed, err := rootAppResolveActiveRelease(home, executable); err == nil || !installed {
		t.Fatalf("missing active release files = installed %v, err %v; want installed-but-invalid", installed, err)
	}
	if err := os.MkdirAll(releaseDir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{executable, filepath.Join(releaseDir, "network.sh")} {
		if err := os.WriteFile(path, []byte("test"), 0700); err != nil {
			t.Fatal(err)
		}
	}

	otherExecutable := filepath.Join(home, "app-runtime", "releases", strings.Repeat("b", 32), "bettboxd")
	if _, installed, err := rootAppResolveActiveRelease(home, otherExecutable); err == nil || !installed {
		t.Fatalf("mismatched active executable = installed %v, err %v; want installed-but-invalid", installed, err)
	}

	got, installed, err := rootAppResolveActiveRelease(home, executable)
	if err != nil || !installed || got != release {
		t.Fatalf("valid active release = (%q, %v, %v), want (%q, true, nil)", got, installed, err, release)
	}
}

type rootAppRuntimeTestProcess struct {
	identity rootAppProcess
	argv     []string
}

func rootAppRuntimeTestFixture(t *testing.T) (home, executable, network string) {
	t.Helper()
	home = rootAppBootTestHome(t)
	release := filepath.Join(home, "app-runtime", "releases", strings.Repeat("a", 32))
	if err := os.MkdirAll(release, 0700); err != nil {
		t.Fatal(err)
	}
	executable = filepath.Join(release, "bettboxd")
	network = filepath.Join(release, "network.sh")
	for _, path := range []string{executable, network} {
		if err := os.WriteFile(path, []byte("test"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(home, "app-runtime", "releases"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := rootAtomicWrite(filepath.Join(home, "app-runtime", "active"), []byte(strings.Repeat("a", 32)+"\n")); err != nil {
		t.Fatal(err)
	}
	if err := rootAtomicWrite(filepath.Join(home, "app-runtime", "owner"), []byte("package=com.appshub.bettbox.debug\npackage_uid=10001\nprevious_release=\n")); err != nil {
		t.Fatal(err)
	}
	if err := rootAtomicWrite(filepath.Join(home, "run", "network.owner"), []byte("current-boot\n")); err != nil {
		t.Fatal(err)
	}
	return home, executable, network
}

type rootAppRuntimeTestSeams struct {
	processes            map[int]rootAppRuntimeTestProcess
	signals              []int
	supervisorBusy       bool
	daemonBusy           bool
	daemonLockHeld       bool
	probeSawDaemonLock   bool
	cleanupSawDaemonLock bool
	controlProbeCalls    int
	cleanupCalls         []string
	cleanupError         error
	activeRuntime        bool
}

func installRootAppRuntimeTestSeams(t *testing.T, state *rootAppRuntimeTestSeams) {
	t.Helper()
	oldInspect := rootAppInspectProcess
	oldSignal := rootAppSignalProcess
	oldLock := rootAppAcquireLock
	oldControlProbe := rootAppControlProbe
	oldCleanup := rootAppNetworkCleanup
	oldSleep := rootAppSleep
	rootAppInspectProcess = func(pid int) (rootAppProcess, []string, error) {
		process, ok := state.processes[pid]
		if !ok {
			return rootAppProcess{}, nil, os.ErrNotExist
		}
		return process.identity, append([]string(nil), process.argv...), nil
	}
	rootAppSignalProcess = func(process rootAppProcess, _ []string, signal syscall.Signal) error {
		state.signals = append(state.signals, process.PID)
		if signal != syscall.SIGTERM && signal != syscall.SIGKILL {
			return errors.New("unexpected signal")
		}
		delete(state.processes, process.PID)
		if process.PID == 42 {
			state.activeRuntime = false
		}
		if process.PID == 11 {
			state.supervisorBusy = false
		}
		return nil
	}
	rootAppAcquireLock = func(path string) (func(), error) {
		if filepath.Base(path) == "supervisor.lock" && state.supervisorBusy {
			return nil, errors.New("busy")
		}
		if filepath.Base(path) == "daemon.lock" {
			if state.daemonBusy {
				return nil, errors.New("busy")
			}
			state.daemonLockHeld = true
			return func() { state.daemonLockHeld = false }, nil
		}
		return func() {}, nil
	}
	rootAppControlProbe = func() bool {
		state.controlProbeCalls++
		state.probeSawDaemonLock = state.daemonLockHeld
		return state.activeRuntime
	}
	rootAppNetworkCleanup = func(home, network string) error {
		state.cleanupCalls = append(state.cleanupCalls, network)
		state.cleanupSawDaemonLock = state.daemonLockHeld
		if state.cleanupError != nil {
			return state.cleanupError
		}
		state.activeRuntime = false
		err := os.Remove(filepath.Join(home, "run", "network.owner"))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	rootAppSleep = func(time.Duration) {}
	t.Cleanup(func() {
		rootAppInspectProcess = oldInspect
		rootAppSignalProcess = oldSignal
		rootAppAcquireLock = oldLock
		rootAppControlProbe = oldControlProbe
		rootAppNetworkCleanup = oldCleanup
		rootAppSleep = oldSleep
	})
}

func TestSignalRootAppProcessUsesPidfdBoundToVerifiedIdentity(t *testing.T) {
	expected := rootAppProcess{PID: 42, Executable: "/data/adb/bettbox/app-runtime/releases/abc/bettboxd", Start: "123"}
	expectedArgv := []string{expected.Executable, "app-supervise", "--data-dir", "/data/adb/bettbox", "--network-script", "/data/adb/bettbox/app-runtime/releases/abc/network.sh"}
	var openedPID, sentFD, closedFD int
	var sentSignal syscall.Signal
	var inspectedArgv []string
	oldOpen, oldSignal, oldClose, oldInspect := rootAppPidfdOpen, rootAppPidfdSignal, rootAppPidfdClose, rootAppPidfdInspect
	rootAppPidfdOpen = func(pid int) (int, error) {
		openedPID = pid
		return 77, nil
	}
	rootAppPidfdSignal = func(fd int, signal syscall.Signal) error {
		sentFD, sentSignal = fd, signal
		return nil
	}
	rootAppPidfdClose = func(fd int) error {
		closedFD = fd
		return nil
	}
	rootAppPidfdInspect = func(pid int) (rootAppProcess, []string, error) {
		if pid != expected.PID {
			return rootAppProcess{}, nil, errors.New("unexpected PID")
		}
		inspectedArgv = append([]string(nil), expectedArgv...)
		return expected, expectedArgv, nil
	}
	t.Cleanup(func() {
		rootAppPidfdOpen, rootAppPidfdSignal, rootAppPidfdClose, rootAppPidfdInspect = oldOpen, oldSignal, oldClose, oldInspect
	})

	if err := signalRootAppProcess(expected, expectedArgv, syscall.SIGTERM); err != nil {
		t.Fatalf("signal verified process: %v", err)
	}
	if openedPID != expected.PID || sentFD != 77 || sentSignal != syscall.SIGTERM || closedFD != 77 || !rootAppArgsEqual(inspectedArgv, expectedArgv) {
		t.Fatalf("pidfd flow = open PID %d, send fd %d signal %v, close fd %d, inspected argv %v", openedPID, sentFD, sentSignal, closedFD, inspectedArgv)
	}
}

func TestSignalRootAppProcessRejectsReusedPIDBeforeSending(t *testing.T) {
	expected := rootAppProcess{PID: 42, Executable: "/data/adb/bettbox/app-runtime/releases/abc/bettboxd", Start: "123"}
	reused := rootAppProcess{PID: 42, Executable: "/system/bin/unrelated", Start: "456"}
	expectedArgv := []string{expected.Executable, "serve"}
	var sent, closed bool
	oldOpen, oldSignal, oldClose, oldInspect := rootAppPidfdOpen, rootAppPidfdSignal, rootAppPidfdClose, rootAppPidfdInspect
	rootAppPidfdOpen = func(pid int) (int, error) { return 77, nil }
	rootAppPidfdSignal = func(int, syscall.Signal) error {
		sent = true
		return nil
	}
	rootAppPidfdClose = func(int) error { closed = true; return nil }
	rootAppPidfdInspect = func(int) (rootAppProcess, []string, error) { return reused, expectedArgv, nil }
	t.Cleanup(func() {
		rootAppPidfdOpen, rootAppPidfdSignal, rootAppPidfdClose, rootAppPidfdInspect = oldOpen, oldSignal, oldClose, oldInspect
	})

	if err := signalRootAppProcess(expected, expectedArgv, syscall.SIGKILL); err == nil {
		t.Fatal("accepted a PID reused by another process")
	}
	if sent {
		t.Fatal("sent a signal to a pidfd whose identity did not match")
	}
	if !closed {
		t.Fatal("did not close pidfd after identity mismatch")
	}
}

func TestSignalRootAppProcessRejectsReusedPIDWithMatchingStartAndExecutableButDifferentArgs(t *testing.T) {
	expected := rootAppProcess{PID: 42, Executable: "/data/adb/bettbox/app-runtime/releases/abc/bettboxd", Start: "123"}
	expectedArgv := []string{expected.Executable, "app-supervise", "--data-dir", "/data/adb/bettbox"}
	var sent bool
	oldOpen, oldSignal, oldClose, oldInspect := rootAppPidfdOpen, rootAppPidfdSignal, rootAppPidfdClose, rootAppPidfdInspect
	rootAppPidfdOpen = func(int) (int, error) { return 77, nil }
	rootAppPidfdSignal = func(int, syscall.Signal) error { sent = true; return nil }
	rootAppPidfdClose = func(int) error { return nil }
	rootAppPidfdInspect = func(int) (rootAppProcess, []string, error) {
		return expected, []string{expected.Executable, "serve", "--data-dir", "/data/adb/bettbox"}, nil
	}
	t.Cleanup(func() {
		rootAppPidfdOpen, rootAppPidfdSignal, rootAppPidfdClose, rootAppPidfdInspect = oldOpen, oldSignal, oldClose, oldInspect
	})

	if err := signalRootAppProcess(expected, expectedArgv, syscall.SIGTERM); err == nil {
		t.Fatal("accepted a recycled PID with a different command line")
	}
	if sent {
		t.Fatal("sent a signal to a pidfd whose command line did not match")
	}
}

func TestSignalRootAppProcessFallsBackOnENOSYSAfterMatchingIdentity(t *testing.T) {
	expected := rootAppProcess{PID: 42, Executable: "/data/adb/bettbox/app-runtime/releases/abc/bettboxd", Start: "123"}
	expectedArgv := []string{expected.Executable, "app-supervise", "--data-dir", "/data/adb/bettbox"}
	var legacyPID int
	var legacySignal syscall.Signal
	var pidfdSignalCalled bool
	oldOpen, oldSignal, oldClose, oldInspect, oldLegacy := rootAppPidfdOpen, rootAppPidfdSignal, rootAppPidfdClose, rootAppPidfdInspect, rootAppLegacySignal
	rootAppPidfdOpen = func(int) (int, error) { return -1, syscall.ENOSYS }
	rootAppPidfdSignal = func(int, syscall.Signal) error { pidfdSignalCalled = true; return nil }
	rootAppPidfdClose = func(int) error { return nil }
	rootAppPidfdInspect = func(int) (rootAppProcess, []string, error) { return expected, expectedArgv, nil }
	rootAppLegacySignal = func(pid int, signal syscall.Signal) error {
		legacyPID, legacySignal = pid, signal
		return nil
	}
	t.Cleanup(func() {
		rootAppPidfdOpen, rootAppPidfdSignal, rootAppPidfdClose, rootAppPidfdInspect, rootAppLegacySignal = oldOpen, oldSignal, oldClose, oldInspect, oldLegacy
	})

	if err := signalRootAppProcess(expected, expectedArgv, syscall.SIGTERM); err != nil {
		t.Fatalf("expected ENOSYS legacy fallback to succeed: %v", err)
	}
	if legacyPID != expected.PID || legacySignal != syscall.SIGTERM || pidfdSignalCalled {
		t.Fatalf("legacy fallback = PID %d signal %v, pidfd signal called=%v", legacyPID, legacySignal, pidfdSignalCalled)
	}
}

func TestSignalRootAppProcessRejectsENOSYSFallbackOnIdentityMismatch(t *testing.T) {
	expected := rootAppProcess{PID: 42, Executable: "/data/adb/bettbox/app-runtime/releases/abc/bettboxd", Start: "123"}
	reused := rootAppProcess{PID: 42, Executable: expected.Executable, Start: "456"}
	expectedArgv := []string{expected.Executable, "app-supervise", "--data-dir", "/data/adb/bettbox"}
	var legacySignalCalled bool
	oldOpen, oldSignal, oldClose, oldInspect, oldLegacy := rootAppPidfdOpen, rootAppPidfdSignal, rootAppPidfdClose, rootAppPidfdInspect, rootAppLegacySignal
	rootAppPidfdOpen = func(int) (int, error) { return -1, syscall.ENOSYS }
	rootAppPidfdSignal = func(int, syscall.Signal) error { return nil }
	rootAppPidfdClose = func(int) error { return nil }
	rootAppPidfdInspect = func(int) (rootAppProcess, []string, error) { return reused, expectedArgv, nil }
	rootAppLegacySignal = func(int, syscall.Signal) error {
		legacySignalCalled = true
		return nil
	}
	t.Cleanup(func() {
		rootAppPidfdOpen, rootAppPidfdSignal, rootAppPidfdClose, rootAppPidfdInspect, rootAppLegacySignal = oldOpen, oldSignal, oldClose, oldInspect, oldLegacy
	})

	if err := signalRootAppProcess(expected, expectedArgv, syscall.SIGTERM); err == nil {
		t.Fatal("accepted ENOSYS fallback after start time changed")
	}
	if legacySignalCalled {
		t.Fatal("sent a PID-only signal after identity mismatch")
	}
}

func TestSignalRootAppProcessDoesNotFallbackForOtherPidfdErrors(t *testing.T) {
	expected := rootAppProcess{PID: 42, Executable: "/data/adb/bettbox/app-runtime/releases/abc/bettboxd", Start: "123"}
	var inspectCalled, legacySignalCalled bool
	oldOpen, oldSignal, oldClose, oldInspect, oldLegacy := rootAppPidfdOpen, rootAppPidfdSignal, rootAppPidfdClose, rootAppPidfdInspect, rootAppLegacySignal
	rootAppPidfdOpen = func(int) (int, error) { return -1, syscall.EPERM }
	rootAppPidfdSignal = func(int, syscall.Signal) error { return nil }
	rootAppPidfdClose = func(int) error { return nil }
	rootAppPidfdInspect = func(int) (rootAppProcess, []string, error) {
		inspectCalled = true
		return expected, []string{}, nil
	}
	rootAppLegacySignal = func(int, syscall.Signal) error {
		legacySignalCalled = true
		return nil
	}
	t.Cleanup(func() {
		rootAppPidfdOpen, rootAppPidfdSignal, rootAppPidfdClose, rootAppPidfdInspect, rootAppLegacySignal = oldOpen, oldSignal, oldClose, oldInspect, oldLegacy
	})

	if err := signalRootAppProcess(expected, []string{}, syscall.SIGTERM); err == nil {
		t.Fatal("expected non-ENOSYS pidfd error")
	}
	if inspectCalled || legacySignalCalled {
		t.Fatal("non-ENOSYS pidfd error entered legacy fallback")
	}
}

func TestRootAppStopHoldsDaemonLockAcrossControlProbeAndNetworkCleanup(t *testing.T) {
	home, _, network := rootAppRuntimeTestFixture(t)
	state := &rootAppRuntimeTestSeams{processes: map[int]rootAppRuntimeTestProcess{}}
	installRootAppRuntimeTestSeams(t, state)

	if err := rootAppStop(home, network); err != nil {
		t.Fatalf("stop App runtime: %v", err)
	}
	if !state.probeSawDaemonLock {
		t.Fatal("shared daemon lock was not held during the control-port probe")
	}
	if !state.cleanupSawDaemonLock {
		t.Fatal("shared daemon lock was not held during network cleanup")
	}
	if state.daemonLockHeld {
		t.Fatal("shared daemon lock remained held after App stop returned")
	}
}

func TestRootAppStopChecksCaptureAfterAllRuntimeRecordsAreLost(t *testing.T) {
	for _, cleanupFails := range []bool{false, true} {
		t.Run(fmt.Sprintf("cleanupFails=%t", cleanupFails), func(t *testing.T) {
			home, executable, network := rootAppRuntimeTestFixture(t)
			if err := os.Remove(filepath.Join(home, "run", "network.owner")); err != nil {
				t.Fatal(err)
			}
			state := &rootAppRuntimeTestSeams{processes: map[int]rootAppRuntimeTestProcess{}}
			if cleanupFails {
				state.cleanupError = errors.New("unverified capture artifacts remain")
			}
			installRootAppRuntimeTestSeams(t, state)

			err := rootAppUninstall(home, network)
			if (err != nil) != cleanupFails {
				t.Fatalf("uninstall error = %v, cleanupFails = %t", err, cleanupFails)
			}
			if len(state.cleanupCalls) != 1 || state.cleanupCalls[0] != network {
				t.Fatalf("network cleanup calls = %v, want fallback script %q", state.cleanupCalls, network)
			}
			if !state.cleanupSawDaemonLock {
				t.Fatal("shared daemon lock was not held during orphan capture check")
			}
			if cleanupFails {
				if _, err := os.Stat(executable); err != nil {
					t.Fatalf("release binary removed before capture cleanup was confirmed: %v", err)
				}
			}
		})
	}
}

func TestRootAppStopRefusesCleanupWhenSharedDaemonLockIsBusy(t *testing.T) {
	home, _, network := rootAppRuntimeTestFixture(t)
	state := &rootAppRuntimeTestSeams{
		processes:  map[int]rootAppRuntimeTestProcess{},
		daemonBusy: true,
	}
	installRootAppRuntimeTestSeams(t, state)

	if err := rootAppStop(home, network); err == nil {
		t.Fatal("stop accepted a busy shared daemon lock")
	}
	if state.controlProbeCalls != 0 || len(state.cleanupCalls) != 0 {
		t.Fatalf("Root runtime lock contention did not fail closed: probes=%d cleanup=%v", state.controlProbeCalls, state.cleanupCalls)
	}
	if _, err := os.Stat(filepath.Join(home, "run", "network.owner")); err != nil {
		t.Fatalf("network ownership marker was removed while daemon lock was busy: %v", err)
	}
}

func TestRootAppStopTerminatesExactOrphanAppDaemonBeforeNetworkCleanup(t *testing.T) {
	home, executable, network := rootAppRuntimeTestFixture(t)
	state := &rootAppRuntimeTestSeams{
		processes:     map[int]rootAppRuntimeTestProcess{},
		activeRuntime: true,
	}
	state.processes[42] = rootAppRuntimeTestProcess{
		identity: rootAppProcess{PID: 42, Executable: executable, Start: "123"},
		argv:     []string{executable, "serve", "--data-dir", home, "--network-script", network},
	}
	if err := os.WriteFile(filepath.Join(home, "run", "daemon.pid"), []byte("42\n"), 0600); err != nil {
		t.Fatal(err)
	}
	installRootAppRuntimeTestSeams(t, state)

	if err := rootAppStop(home, network); err != nil {
		t.Fatalf("stop orphan app daemon: %v", err)
	}
	if len(state.signals) != 1 || state.signals[0] != 42 {
		t.Fatalf("signals = %v, want exact orphan app PID 42", state.signals)
	}
	if len(state.cleanupCalls) != 1 || state.cleanupCalls[0] != network {
		t.Fatalf("network cleanup calls = %v, want %q", state.cleanupCalls, network)
	}
	if _, err := os.Stat(filepath.Join(home, "run", "network.owner")); !os.IsNotExist(err) {
		t.Fatalf("network ownership marker survived successful cleanup: %v", err)
	}
}

func TestRootAppStopSignalsVerifiedSupervisorAndWaitsForCleanup(t *testing.T) {
	home, executable, network := rootAppRuntimeTestFixture(t)
	recorded := rootAppProcess{PID: 11, Executable: executable, Start: "123"}
	raw, err := json.Marshal(recorded)
	if err != nil {
		t.Fatal(err)
	}
	if err := rootAtomicWrite(filepath.Join(home, "run", "app-supervisor.json"), raw); err != nil {
		t.Fatal(err)
	}
	state := &rootAppRuntimeTestSeams{
		processes: map[int]rootAppRuntimeTestProcess{
			11: {
				identity: recorded,
				argv:     []string{executable, "app-supervise", "--data-dir", home, "--network-script", network},
			},
		},
		supervisorBusy: true,
	}
	installRootAppRuntimeTestSeams(t, state)

	if err := rootAppStop(home, network); err != nil {
		t.Fatalf("stop verified supervisor: %v", err)
	}
	if len(state.signals) != 1 || state.signals[0] != 11 {
		t.Fatalf("signals = %v, want SIGTERM to verified supervisor PID 11", state.signals)
	}
	if len(state.cleanupCalls) != 1 || state.cleanupCalls[0] != network {
		t.Fatalf("network cleanup calls = %v, want %q", state.cleanupCalls, network)
	}
	if _, err := os.Stat(filepath.Join(home, "run", "network.owner")); !os.IsNotExist(err) {
		t.Fatalf("network ownership marker survived successful cleanup: %v", err)
	}
}

func TestRootAppStopRefusesMismatchedSupervisorCommandLine(t *testing.T) {
	home, executable, network := rootAppRuntimeTestFixture(t)
	recorded := rootAppProcess{PID: 11, Executable: executable, Start: "123"}
	raw, err := json.Marshal(recorded)
	if err != nil {
		t.Fatal(err)
	}
	if err := rootAtomicWrite(filepath.Join(home, "run", "app-supervisor.json"), raw); err != nil {
		t.Fatal(err)
	}
	state := &rootAppRuntimeTestSeams{
		processes: map[int]rootAppRuntimeTestProcess{
			11: {
				identity: recorded,
				argv:     []string{executable, "app-supervise", "--data-dir", "/other", "--network-script", network},
			},
		},
		supervisorBusy: true,
	}
	installRootAppRuntimeTestSeams(t, state)

	if err := rootAppStop(home, network); err == nil {
		t.Fatal("stop accepted a PID record with a mismatched App data directory")
	}
	if len(state.signals) != 0 || len(state.cleanupCalls) != 0 {
		t.Fatalf("mismatched process was touched: signals=%v cleanup=%v", state.signals, state.cleanupCalls)
	}
}

func TestRootAppUninstallFailsClosedForForeignRuntime(t *testing.T) {
	home, executable, network := rootAppRuntimeTestFixture(t)
	foreign := filepath.Join(filepath.Dir(home), "modules", "bettbox", "bettboxd")
	state := &rootAppRuntimeTestSeams{
		processes: map[int]rootAppRuntimeTestProcess{
			42: {
				identity: rootAppProcess{PID: 42, Executable: foreign, Start: "123"},
				argv:     []string{foreign, "serve", "--data-dir", home, "--network-script", filepath.Join(filepath.Dir(foreign), "network.sh")},
			},
		},
		activeRuntime: true,
	}
	if err := os.WriteFile(filepath.Join(home, "run", "daemon.pid"), []byte("42\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := rootAppInstallBoot(home); err != nil {
		t.Fatal(err)
	}
	installRootAppRuntimeTestSeams(t, state)

	if err := rootAppUninstall(home, network); err == nil {
		t.Fatal("uninstall succeeded while a foreign Root runtime was active")
	}
	if len(state.signals) != 0 || len(state.cleanupCalls) != 0 {
		t.Fatalf("foreign runtime was touched: signals=%v cleanup=%v", state.signals, state.cleanupCalls)
	}
	for _, path := range []string{
		filepath.Join(home, "app-runtime", "active"),
		filepath.Join(home, "app-runtime", "owner"),
		rootAppBootPath(home),
		filepath.Join(home, "run", "network.owner"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("runtime file %s was removed or changed: %v", path, err)
		}
	}
	if _, err := os.Stat(executable); err != nil {
		t.Errorf("App release binary was removed: %v", err)
	}
}

func TestRootAppUninstallPreservesRuntimeOnNetworkCleanupFailure(t *testing.T) {
	home, executable, network := rootAppRuntimeTestFixture(t)
	state := &rootAppRuntimeTestSeams{
		processes:    map[int]rootAppRuntimeTestProcess{},
		cleanupError: errors.New("network cleanup failed"),
	}
	installRootAppRuntimeTestSeams(t, state)
	if err := rootAppInstallBoot(home); err != nil {
		t.Fatal(err)
	}

	if err := rootAppUninstall(home, network); err == nil {
		t.Fatal("uninstall succeeded despite failed network cleanup")
	}
	for _, path := range []string{
		filepath.Join(home, "app-runtime", "active"),
		filepath.Join(home, "app-runtime", "owner"),
		rootAppBootPath(home),
		filepath.Join(home, "run", "network.owner"),
		executable,
		network,
	} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("runtime file %s was removed despite failed cleanup: %v", path, err)
		}
	}
}
