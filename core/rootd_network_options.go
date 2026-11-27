//go:build bettboxd

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"core/rootcontrol"
	"core/state"
)

// Root networking owns these settings; none of them starts AndroidVpnService.
// Call setters under the daemon operation lock, as with setNetwork.
type rootNetworkOptions struct {
	AccessControl state.AccessControl `json:"accessControl"`
	BypassPrivate bool                `json:"bypassPrivate"`
	MTU           uint32              `json:"mtu"`
	Stack         string              `json:"stack"`
}

const rootNetworkMaxPackages = 4096

// Fixed Android source, deliberately not configurable through RPC. These seams
// also let host tests exercise transactions without touching Android networking.
var rootReadPackagesList = func() ([]byte, error) {
	return rootReadFile("/data/system/packages.list", 4<<20)
}
var rootNetworkWrite = rootAtomicWrite
var rootNetworkStop = (*rootDaemon).stopRuntime
var rootNetworkStart = (*rootDaemon).startRuntime
var rootPackageName = regexp.MustCompile(`^[A-Za-z0-9_]+(\.[A-Za-z0-9_]+)*$`)

func defaultRootNetworkOptions() rootNetworkOptions {
	return rootNetworkOptions{
		AccessControl: state.AccessControl{Mode: "rejectSelected", AcceptList: []string{}, RejectList: []string{}},
		BypassPrivate: true,
		MTU:           9000,
		Stack:         "gvisor",
	}
}

func rootNormalizeNetworkOptions(next rootNetworkOptions) (rootNetworkOptions, error) {
	// IPv6 requires at least 1280; the kernel TUN maximum is 65535.
	if next.MTU < 1280 || next.MTU > 65535 {
		return next, rootError("bad_request", "Root MTU must be between 1280 and 65535")
	}
	switch next.Stack {
	case "gvisor", "system", "mixed": // LC.Tun / constant.TUNStack, all supported by sing_tun.
	default:
		return next, rootError("bad_request", "Root TUN stack must be gvisor, system or mixed")
	}
	switch next.AccessControl.Mode {
	case "acceptSelected", "rejectSelected": // Dart AccessControlMode's actual JSON values.
	default:
		return next, rootError("bad_request", "invalid application access control mode")
	}
	packageBytes := 0
	normalize := func(list []string) ([]string, error) {
		if len(list) > rootNetworkMaxPackages {
			return nil, rootError("bad_request", "too many application packages")
		}
		seen := make(map[string]bool, len(list))
		out := make([]string, 0, len(list))
		for _, name := range list {
			if len(name) > 255 || !rootPackageName.MatchString(name) {
				return nil, rootError("bad_request", "invalid application package name")
			}
			if !seen[name] {
				out = append(out, name)
				packageBytes += len(name) + 3
				if packageBytes > 512<<10 {
					return nil, rootError("bad_request", "application package lists are too large")
				}
				seen[name] = true
			}
		}
		sort.Strings(out)
		return out, nil
	}
	var err error
	next.AccessControl.AcceptList, err = normalize(next.AccessControl.AcceptList)
	if err == nil {
		next.AccessControl.RejectList, err = normalize(next.AccessControl.RejectList)
	}
	return next, err
}

func rootCloneNetworkOptions(o rootNetworkOptions) rootNetworkOptions {
	o.AccessControl.AcceptList = append([]string{}, o.AccessControl.AcceptList...)
	o.AccessControl.RejectList = append([]string{}, o.AccessControl.RejectList...)
	return o
}

func (d *rootDaemon) networkOptionsPath() string {
	return filepath.Join(d.home, "state", "network-options.json")
}
func (d *rootDaemon) networkPolicyPath() string {
	return filepath.Join(d.home, "state", "network-policy")
}

// The same private-file model as other daemon state, including rejection of
// symlinks and non-private files. An absent file is a backwards-compatible default.
func rootReadNetworkState(path string) ([]byte, error) {
	b, err := rootReadFile(path, 1<<20)
	if err != nil {
		return nil, err
	}
	st, err := os.Lstat(path)
	if err != nil || !rootPrivate(st) {
		return nil, errors.New("unsafe network state file")
	}
	return b, nil
}

func (d *rootDaemon) loadNetworkOptions() error {
	d.networkOptions = defaultRootNetworkOptions()
	b, err := rootReadNetworkState(d.networkOptionsPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	next := defaultRootNetworkOptions()
	if err == nil {
		err = rootcontrol.Decode(b, &next)
	}
	if err == nil {
		next, err = rootNormalizeNetworkOptions(next)
	}
	if err != nil {
		return rootError("state_invalid", "saved Root network settings are invalid; network capture was not restored")
	}
	d.networkOptions = next
	return nil
}

// Missing/uninstalled packages contribute no UID: allow mode captures none of
// their traffic, deny mode does not accidentally exempt a newly reused UID.
// Android shared-UID packages are necessarily handled together. packages.list
// supplies the installed UIDs; this does not infer other Android user profiles.
func rootNetworkPolicy(options rootNetworkOptions, packages []byte) ([]byte, error) {
	options, err := rootNormalizeNetworkOptions(options)
	if err != nil {
		return nil, err
	}
	access, sharedDNS := "all", "capture"
	uids := map[uint32]bool{}
	if options.AccessControl.Enable {
		access, sharedDNS = "deny", "bypass"
		list := options.AccessControl.RejectList
		if options.AccessControl.Mode == "acceptSelected" {
			access, list = "allow", options.AccessControl.AcceptList
		}
		wanted := make(map[string]bool, len(list))
		for _, name := range list {
			wanted[name] = true
		}
		resolved := map[string]uint32{}
		scanner := bufio.NewScanner(bytes.NewReader(packages))
		for scanner.Scan() {
			fields := strings.Fields(scanner.Text())
			if len(fields) == 0 || !wanted[fields[0]] {
				continue
			}
			if len(fields) < 2 {
				return nil, rootError("packages_invalid", "cannot safely resolve installed application UIDs")
			}
			// ParseUint alone accepts a leading '+', which the policy must not.
			for _, c := range fields[1] {
				if c < '0' || c > '9' {
					return nil, rootError("packages_invalid", "invalid installed application UID")
				}
			}
			uid, e := strconv.ParseUint(fields[1], 10, 31)
			if e != nil || uid == 0 {
				return nil, rootError("packages_invalid", "invalid installed application UID")
			}
			u := uint32(uid)
			if previous, ok := resolved[fields[0]]; ok && previous != u {
				return nil, rootError("packages_invalid", "ambiguous installed application UID")
			}
			resolved[fields[0]] = u
			// netd DNS cannot be assigned back to a selected app. Keep UID 1051
			// direct whenever access control is active, just like shared UID 0 DNS.
			if u != 1051 {
				uids[u] = true
			}
		}
		if scanner.Err() != nil {
			return nil, rootError("packages_invalid", "cannot safely read installed application UIDs")
		}
	}
	ordered := make([]int, 0, len(uids))
	for uid := range uids {
		ordered = append(ordered, int(uid))
	}
	sort.Ints(ordered)
	private := 0
	if options.BypassPrivate {
		private = 1
	}
	var out strings.Builder
	fmt.Fprintf(&out, "version 1\naccess %s\nbypass-private %d\nshared-dns %s\n", access, private, sharedDNS)
	for _, uid := range ordered {
		fmt.Fprintf(&out, "uid %d\n", uid)
	}
	return []byte(out.String()), nil
}

func rootBuildNetworkPolicy(options rootNetworkOptions) ([]byte, error) {
	var packages []byte
	if options.AccessControl.Enable {
		var err error
		packages, err = rootReadPackagesList()
		if err != nil {
			return nil, rootError("packages_unavailable", "cannot read Android installed application UIDs; network settings were not applied")
		}
	}
	return rootNetworkPolicy(options, packages)
}

// Refresh before startRuntime and firewall status/repair so package changes
// cannot leave stale UIDs installed. Identical policy does not rewrite flash.
func (d *rootDaemon) writeNetworkPolicy() error {
	policy, err := rootBuildNetworkPolicy(d.networkOptions)
	if err != nil {
		return err
	}
	previous, err := rootReadNetworkState(d.networkPolicyPath())
	if err == nil && bytes.Equal(previous, policy) {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return rootError("state_invalid", "cannot safely read Root network policy")
	}
	if err = rootNetworkWrite(d.networkPolicyPath(), policy); err != nil {
		return rootError("state_write_failed", "cannot persist Root network policy")
	}
	return nil
}

func (d *rootDaemon) setNetworkOptions(next rootNetworkOptions) (any, error) {
	next, err := rootNormalizeNetworkOptions(next)
	if err != nil {
		return nil, err
	}
	if err := d.enforceRuntimePolicy(d.intent.DesiredRunning); err != nil {
		return nil, err
	}
	previous := rootCloneNetworkOptions(d.networkOptions)
	if reflect.DeepEqual(previous, next) {
		return rootCloneNetworkOptions(next), nil
	}
	policy, err := rootBuildNetworkPolicy(next)
	if err != nil {
		return nil, err
	}
	paths := []string{d.networkPolicyPath(), d.networkOptionsPath()}
	old := make([][]byte, len(paths))
	for i, path := range paths {
		old[i], err = rootReadNetworkState(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, rootError("state_invalid", "cannot safely snapshot Root network settings")
		}
	}
	encoded, err := json.Marshal(next)
	if err != nil {
		return nil, err
	}
	wasRunning := d.rt.ready || d.rt.networkReady
	finishError := func(e error) (any, error) {
		d.record(e)
		d.publish()
		return nil, e
	}
	if wasRunning {
		if err = rootNetworkStop(d); err != nil {
			return finishError(err)
		}
	}
	d.networkOptions = rootCloneNetworkOptions(next)
	written := 0
	for i, data := range [][]byte{policy, encoded} {
		if err = rootNetworkWrite(paths[i], data); err != nil {
			err = rootError("state_write_failed", "cannot persist Root network settings")
			break
		}
		written++
	}
	started := false
	if err == nil && wasRunning {
		started = true
		err = rootNetworkStart(d)
	}
	if err != nil {
		// A failed start may have installed some rules/sockets. Remove those
		// before restoring either file or opening the previous runtime again.
		var rollbackErr error
		if started {
			rollbackErr = rootNetworkStop(d)
		}
		d.networkOptions = previous
		for i := written - 1; i >= 0; i-- {
			var e error
			if old[i] == nil {
				e = os.Remove(paths[i])
				if errors.Is(e, os.ErrNotExist) {
					e = nil
				}
			} else {
				e = rootNetworkWrite(paths[i], old[i])
			}
			rollbackErr = errors.Join(rollbackErr, e)
		}
		if rollbackErr == nil && wasRunning {
			rollbackErr = rootNetworkStart(d)
			if rollbackErr != nil {
				_ = rootNetworkStop(d)
			}
		}
		if rollbackErr != nil {
			return finishError(rootError("rollback_failed", "could not fully restore previous Root network settings; check service status before retrying"))
		}
		return finishError(err)
	}
	// DesiredRunning and the active configuration revision are intentionally
	// untouched: editing options never changes the user's start/stop intent.
	if err := d.reconcileRuntimePolicy(); err != nil {
		return finishError(err)
	}
	d.record(nil)
	d.publish()
	return rootCloneNetworkOptions(next), nil
}
