//go:build bettboxd

package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"core/rootcontrol"
	"core/toolbox"
	"github.com/metacubex/mihomo/constant"
)

var rootSourceCommit = "development"
var rootCoreVersion = "development"

const rootDefaultHome = "/data/adb/bettbox"

type rootStatus struct {
	ControlAlive   bool              `json:"controlAlive"`
	CoreReady      bool              `json:"coreReady"`
	ConfigReady    bool              `json:"configReady"`
	NetworkReady   bool              `json:"networkReady"`
	DesiredRunning bool              `json:"desiredRunning"`
	SmartStopped   bool              `json:"smartStopped"`
	DozeSuspended  bool              `json:"dozeSuspended"`
	InstanceID     string            `json:"instanceId"`
	Revision       int64             `json:"revision"`
	LastError      string            `json:"lastError"`
	ErrorCode      string            `json:"errorCode"`
	RunningSince   int64             `json:"runningSince"`
	ProfileID      string            `json:"profileId"`
	ProfileName    string            `json:"profileName"`
	Mode           string            `json:"mode"`
	Selected       map[string]string `json:"selected"`
	NetworkMode    string            `json:"networkMode"`
	Dropin         *rootDropin       `json:"dropin,omitempty"`
}

type rootDaemon struct {
	home, network, id string
	op                chan struct{}
	snapshot          atomic.Pointer[rootStatus]
	intent            rootIntent
	rt                rootRuntime
	last              *rootcontrol.Error
	events            rootEvents
	watchdog          bool
	dropin            rootDropin
	networkOptions    rootNetworkOptions
	runtimePolicy     rootRuntimePolicy
	policy            rootRuntimePolicyState
	networkRecovery   atomic.Uint64
	dnsRefresh        chan struct{}
}

func (d *rootDaemon) record(err error) { d.last = rootPublicError(err) }

func rootPublicError(err error) *rootcontrol.Error {
	if err == nil {
		return nil
	}
	var e *rootcontrol.Error
	if errors.As(err, &e) {
		return e
	}
	return &rootcontrol.Error{Code: "internal_error", Message: "Bettbox daemon operation failed"}
}

func (d *rootDaemon) publish() *rootStatus {
	s := d.intent
	ready := d.rt.ready && !d.rt.failed.Load()
	state := &rootStatus{
		ControlAlive: true, InstanceID: d.id, Revision: s.Revision,
		CoreReady: ready, NetworkReady: ready && d.rt.networkReady,
		ConfigReady:    d.rt.prepared != nil,
		DesiredRunning: s.DesiredRunning, RunningSince: d.rt.since,
		SmartStopped: d.policy.smartStopped, DozeSuspended: d.policy.dozeSuspended.Load(),
		ProfileID: s.ProfileID, ProfileName: s.ProfileName, Mode: s.Mode,
		Selected: rootCloneIntent(s).Selected, NetworkMode: d.networkMode(),
	}
	if d.dropin != (rootDropin{}) {
		rec := d.dropin
		state.Dropin = &rec
	}
	if state.Selected == nil {
		state.Selected = map[string]string{}
	}
	if d.last != nil {
		state.LastError, state.ErrorCode = d.last.Message, d.last.Code
	}
	d.snapshot.Store(state)
	return state
}

func rootMetadata() map[string]any {
	abi := runtime.GOARCH
	switch abi {
	case "amd64":
		abi = "x86_64"
	case "arm64":
		abi = "arm64-v8a"
	}
	return map[string]any{"protocolVersion": rootcontrol.Version, "sourceCommit": rootSourceCommit, "coreVersion": rootCoreVersion, "abi": abi, "capabilities": rootCapabilities()}
}

func rootInitHome(home string) error {
	if !filepath.IsAbs(home) || filepath.Clean(home) != home {
		return errors.New("expected an absolute data directory")
	}
	for _, dir := range []string{"", "state", "config", "run", "logs"} {
		if err := rootPrivateDir(filepath.Join(home, dir)); err != nil {
			return err
		}
	}
	return nil
}

func rootToken(home string, create, rotate bool) (string, error) {
	p := filepath.Join(home, "state", "token")
	if !rotate {
		b, err := rootReadFile(p, 80)
		if err == nil {
			if st, err := os.Lstat(p); err != nil || !rootPrivate(st) {
				return "", errors.New("unsafe token permissions")
			}
			t := strings.TrimSuffix(string(b), "\n")
			if !rootcontrol.IsHex(t, 32) {
				return "", errors.New("invalid token; rotate using root bootstrap")
			}
			return t, nil
		}
		if !create || !errors.Is(err, os.ErrNotExist) {
			return "", errors.New("pairing token unavailable")
		}
	}
	t, err := rootcontrol.RandomHex(32)
	if err != nil {
		return "", err
	}
	// All writers are serialized by token.lock. Readers see the whole old or
	// the whole new token, never a truncated credential.
	if err := rootAtomicWrite(p, []byte(t+"\n")); err != nil {
		return "", err
	}
	return t, nil
}

func rootEnsureToken(home string, rotate bool) (string, error) {
	unlock, err := rootProcessLock(filepath.Join(home, "run", "token.lock"))
	if err != nil {
		return "", errors.New("pairing is already in progress")
	}
	defer unlock()
	return rootToken(home, true, rotate)
}

func (d *rootDaemon) pruneSlots() {
	entries, _ := os.ReadDir(d.slotDir(""))
	for _, e := range entries {
		if e.IsDir() && rootcontrol.IsHex(e.Name(), 16) && e.Name() != d.intent.Slot {
			_ = os.RemoveAll(d.slotDir(e.Name()))
		}
	}
}

func (d *rootDaemon) restore() {
	if err := rootRuntimeFirewall(d, "down"); err != nil {
		d.record(err)
		return
	}
	if d.intent.Slot == "" {
		return
	}
	if err := d.hydrate(); err != nil {
		d.record(err)
		return
	}
	if !d.intent.DesiredRunning {
		return
	}
	if err := d.startRuntime(); err != nil {
		_ = d.stopRuntime()
		d.record(err)
	}
}

func (d *rootDaemon) hydrate() error {
	p, err := d.prepare(d.intent.Slot)
	if err != nil {
		return err
	}
	return d.updateCore(p, d.intent)
}

func (d *rootDaemon) watchOperation() func() {
	if !d.watchdog {
		return func() {}
	}
	t := time.AfterFunc(45*time.Second, func() {
		log.Print("core operation timed out; removing network capture before supervisor recovery")
		_ = d.firewall("down")
		os.Exit(1)
	})
	return func() { t.Stop() }
}

func (d *rootDaemon) run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d.policy.ctx = ctx
	d.policy.wake = make(chan struct{}, 1)
	d.dnsRefresh = make(chan struct{}, 1)
	defer d.setDozeSuspended(false)
	unlock, err := rootProcessLock(filepath.Join(d.home, "run", "daemon.lock"))
	if err != nil {
		return errors.New("Bettbox daemon already owns this data directory")
	}
	defer unlock()
	if _, err := rootEnsureToken(d.home, false); err != nil {
		return err
	}
	ln, err := net.Listen("tcp4", rootcontrol.Addr)
	if err != nil {
		return errors.New("control port is occupied")
	}
	defer ln.Close()

	constant.SetHomeDir(d.home)
	toolbox.InitTrafficStats(d.home)
	initRootPackageResolver()
	rootStartSystemDNS(ctx, d)
	isInit = true
	ensureLogSubscriber()
	isStreamingLogs.Store(true)
	rootEventSink.Store(&d.events)
	defer rootEventSink.Store(nil)
	d.intent, err = d.readIntent()
	if optionsErr := d.loadNetworkOptions(); optionsErr != nil && err == nil {
		err = optionsErr
	}
	if policyErr := d.loadRuntimePolicy(); policyErr != nil && err == nil {
		err = policyErr
	}
	// Fixed system commands run before taking the operation lock.
	d.sampleRuntimePolicy(ctx, d.runtimePolicy)
	if err == nil {
		err = d.writeNetworkPolicy()
	}
	if presentationErr := d.loadPresentationState(); presentationErr != nil {
		log.Print("saved statistics preferences were not loaded")
	}
	d.loadDropin()
	d.record(err)
	if err == nil {
		d.pruneSlots()
	}
	d.publish()
	restoreAllowed := err == nil
	d.op <- struct{}{}
	go func() {
		defer func() { <-d.op }()
		done := d.watchOperation()
		defer done()
		if restoreAllowed {
			d.restore()
		}
		d.publish()
	}()
	go d.watchDropin(ctx)
	go d.watchRuntimePolicy(ctx)
	serverErr := make(chan error, 1)
	go func() { serverErr <- d.accept(ctx, ln) }()
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case err = <-serverErr:
			break loop
		case <-d.policy.wake:
			d.pollRuntime()
		}
	}
	cancel()
	_ = ln.Close()
	// A signal must not wait behind an unresponsive config application.
	select {
	case d.op <- struct{}{}:
		if e := d.stopRuntime(); e != nil {
			return e
		}
	case <-time.After(2 * time.Second):
		if e := rootRuntimeFirewall(d, "down"); e != nil {
			return e
		}
	}
	return err
}

// Sampling is performed by watchRuntimePolicy, outside this lock.
func (d *rootDaemon) pollRuntime() {
	select {
	case d.op <- struct{}{}:
		defer func() { <-d.op }()
		d.checkRuntime()
		d.publish()
	default:
	}
}

func rootVerbNeedsNetworkScript(verb string) bool {
	switch verb {
	case "serve", "app-run", "app-stop", "app-supervise", "app-info", "app-restore", "app-uninstall", "app-prune":
		return true
	default:
		return false
	}
}

func rootMain(args []string) error {
	if len(args) == 1 && (args[0] == "--version" || args[0] == "version") {
		return json.NewEncoder(os.Stdout).Encode(rootMetadata())
	}
	if len(args) == 0 {
		return errors.New("usage: bettboxd --version | serve | pair | rotate | ctl [options] | import <file>")
	}
	verb := args[0]
	fs := flag.NewFlagSet(verb, flag.ContinueOnError)
	home := fs.String("data-dir", rootDefaultHome, "private daemon data")
	var network, explicit string
	if rootVerbNeedsNetworkScript(verb) {
		fs.StringVar(&network, "network-script", "", "trusted Android network script")
	}
	if verb == "serve" {
		fs.StringVar(&explicit, "explicit-only", "false", "a loopback-only HTTP/SOCKS test listener (true/false)")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if runtime.GOOS == "android" && os.Geteuid() != 0 {
		return errors.New("Bettbox daemon management requires root")
	}
	if err := rootInitHome(*home); err != nil {
		return err
	}
	switch verb {
	case "pair", "rotate":
		if fs.NArg() != 0 {
			return errors.New("unexpected pairing arguments")
		}
		t, err := rootEnsureToken(*home, verb == "rotate")
		if err != nil {
			return err
		}
		fmt.Println("BETTBOX_TOKEN:" + t) // authenticated su stdout only
		return nil
	case "app-run", "app-stop", "app-supervise", "app-info", "app-restore", "app-uninstall", "app-prune":
		if fs.NArg() != 0 {
			return errors.New("unexpected App runtime arguments")
		}
		return rootAppMain(verb, *home, network)
	case "serve":
		if fs.NArg() != 0 || (explicit != "true" && (runtime.GOOS != "android" || !filepath.IsAbs(network))) || (explicit == "true" && network != "") {
			return errors.New("serve requires --network-script <absolute trusted path> on Android or --explicit-only=true")
		}
		id, err := rootcontrol.RandomHex(16)
		if err != nil {
			return err
		}
		d := &rootDaemon{home: *home, network: network, id: id, op: make(chan struct{}, 1), watchdog: true}
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
		defer cancel()
		return d.run(ctx)
	case "import":
		if fs.NArg() != 1 {
			return errors.New("usage: bettboxd import [--data-dir PATH] /absolute/profile.yml")
		}
		if err := rootInitHome(*home); err != nil {
			return err
		}
		v, err := importDropin(*home, fs.Arg(0))
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(v)
	case "ctl":
		if fs.NArg() != 1 {
			return errors.New("usage: bettboxd ctl [--data-dir PATH] METHOD (optional JSON on stdin)")
		}
		if err := rootInitHome(*home); err != nil {
			return err
		}
		var payload json.RawMessage = []byte("null")
		if info, _ := os.Stdin.Stat(); info != nil && info.Mode()&os.ModeCharDevice == 0 {
			b, err := io.ReadAll(io.LimitReader(os.Stdin, rootcontrol.MaxFrame+1))
			if err != nil || len(b) > rootcontrol.MaxFrame {
				return errors.New("invalid stdin payload size")
			}
			if len(strings.TrimSpace(string(b))) != 0 {
				if !json.Valid(b) {
					return errors.New("ctl expects JSON on stdin")
				}
				payload = b
			}
		}
		t, err := rootToken(*home, false, false)
		if err != nil {
			return err
		}
		key, _ := hex.DecodeString(t)
		c, err := net.DialTimeout("tcp4", rootcontrol.Addr, 2*time.Second)
		if err != nil {
			return errors.New("control service offline")
		}
		defer c.Close()
		s, err := rootcontrol.Dial(c, key, fs.Arg(0), payload)
		if err != nil {
			return err
		}
		response, err := s.Receive()
		if err != nil {
			return err
		}
		if !response.OK {
			return response.Error
		}
		return json.NewEncoder(os.Stdout).Encode(response.Data)
	default:
		return errors.New("unknown daemon command")
	}
}

func main() {
	if err := rootMain(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func purgeNativeMemory()                    {}
func logError(format string, args ...any)   { log.Printf(format, args...) }
func nextHandle(*Action, ActionResult) bool { return false }
