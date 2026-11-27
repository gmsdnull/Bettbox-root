//go:build bettboxd

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/metacubex/mihomo/component/resolver"
	"github.com/metacubex/mihomo/tunnel"
)

const rootPolicyPoll = 3 * time.Second
const rootPolicyMaxRulesBytes = 512

// Keep this wire object identical to the VPN settings exposed by Flutter.
type rootRuntimePolicy struct {
	SmartAutoStop         bool   `json:"smartAutoStop"`
	SmartAutoStopNetworks string `json:"smartAutoStopNetworks"`
	DozeSuspend           bool   `json:"dozeSuspend"`
}

type rootAddressRule struct {
	prefix  netip.Prefix
	gateway bool
}

type rootPhysicalNetwork struct {
	IPs, Gateways []netip.Addr
}

type rootPolicySample struct {
	At        time.Time
	Network   rootPhysicalNetwork
	NetworkOK bool
	DeepDoze  bool
	DozeOK    bool
}

// Mutable decisions are owned by d.op; the sampler only uses the atomic fields.
type rootRuntimePolicyState struct {
	config        atomic.Pointer[rootRuntimePolicy]
	sample        atomic.Pointer[rootPolicySample]
	wake          chan struct{}
	ctx           context.Context
	networkKnown  bool
	networkKey    string
	networkMatch  bool
	overrideKey   string
	smartStopped  bool
	waiting       bool
	resumePending bool
	idleSince     time.Time
	suspendMu     sync.Mutex
	dozeSuspended atomic.Bool
}

var rootRuntimePolicyWrite = rootAtomicWrite
var rootPolicySuspend = handleSuspend
var rootPolicyResumeConnections = func() {
	handleCloseConnections()
	closeIdleOutbounds(tunnel.Proxies(), tunnel.Providers())
	resolver.ResetConnection()
}

func rootParseIPv4(text string) (netip.Addr, bool) {
	parts := strings.Split(strings.TrimSpace(text), ".")
	if len(parts) != 4 {
		return netip.Addr{}, false
	}
	var octets [4]byte
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if len(part) == 0 || len(part) > 3 {
			return netip.Addr{}, false
		}
		v := 0
		for _, c := range part {
			if c < '0' || c > '9' {
				return netip.Addr{}, false
			}
			v = v*10 + int(c-'0')
		}
		if v > 255 {
			return netip.Addr{}, false
		}
		octets[i] = byte(v)
	}
	return netip.AddrFrom4(octets), true
}

func rootParseAddressRule(text string) (rootAddressRule, bool) {
	text = strings.TrimSpace(text)
	gateway := strings.HasPrefix(strings.ToLower(text), "gateway:")
	if gateway {
		text = strings.TrimSpace(text[len("gateway:"):])
	}
	parts := strings.Split(text, "/")
	if len(parts) > 2 {
		return rootAddressRule{}, false
	}
	addr, ok := rootParseIPv4(parts[0])
	if !ok {
		return rootAddressRule{}, false
	}
	bits := 32
	if len(parts) == 2 {
		prefix := strings.TrimSpace(parts[1])
		if len(prefix) == 0 || len(prefix) > 2 {
			return rootAddressRule{}, false
		}
		for _, c := range prefix {
			if c < '0' || c > '9' {
				return rootAddressRule{}, false
			}
		}
		bits, _ = strconv.Atoi(prefix)
		if bits > 32 {
			return rootAddressRule{}, false
		}
	}
	return rootAddressRule{prefix: netip.PrefixFrom(addr, bits).Masked(), gateway: gateway}, true
}

func rootNormalizeRuntimePolicy(next rootRuntimePolicy) (rootRuntimePolicy, error) {
	if len(next.SmartAutoStopNetworks) > rootPolicyMaxRulesBytes {
		return next, rootError("bad_request", "smart stop network rules are too long")
	}
	rules := make([]string, 0, 5)
	for _, text := range strings.Split(next.SmartAutoStopNetworks, ",") {
		text = strings.TrimSpace(text)
		if text == "" { // Matches NetworkMatcher's empty-entry handling.
			continue
		}
		rule, ok := rootParseAddressRule(text)
		if !ok || len(rules) == 5 {
			return next, rootError("bad_request", "expected at most five IPv4, CIDR or gateway:IPv4/CIDR rules")
		}
		value := rule.prefix.String()
		if rule.prefix.Bits() == 32 && !strings.Contains(text, "/") {
			value = rule.prefix.Addr().String()
		}
		if rule.gateway {
			value = "gateway:" + value
		}
		rules = append(rules, value)
	}
	next.SmartAutoStopNetworks = strings.Join(rules, ",")
	return next, nil
}

// Decode field names exactly, rejecting missing, unknown, duplicate and null
// fields as well as trailing JSON. encoding/json's struct decoder alone accepts
// case-insensitive names, duplicate keys and null booleans.
func rootDecodeRuntimePolicy(raw []byte) (rootRuntimePolicy, error) {
	var next rootRuntimePolicy
	bad := rootError("bad_request", "expected smartAutoStop, smartAutoStopNetworks and dozeSuspend")
	if len(raw) > 4096 {
		return next, bad
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	token, err := dec.Token()
	if err != nil || token != json.Delim('{') {
		return next, bad
	}
	seen := map[string]bool{}
	for dec.More() {
		token, err = dec.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return next, bad
		}
		seen[key] = true
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return next, bad
		}
		switch key {
		case "smartAutoStop", "dozeSuspend":
			if !bytes.Equal(value, []byte("true")) && !bytes.Equal(value, []byte("false")) {
				return next, bad
			}
			if key == "smartAutoStop" {
				next.SmartAutoStop = bytes.Equal(value, []byte("true"))
			} else {
				next.DozeSuspend = bytes.Equal(value, []byte("true"))
			}
		case "smartAutoStopNetworks":
			if len(value) == 0 || value[0] != '"' || json.Unmarshal(value, &next.SmartAutoStopNetworks) != nil {
				return next, bad
			}
		default:
			return next, bad
		}
	}
	if token, err = dec.Token(); err != nil || token != json.Delim('}') || len(seen) != 3 || dec.Decode(new(any)) != io.EOF {
		return next, bad
	}
	return rootNormalizeRuntimePolicy(next)
}

func (d *rootDaemon) runtimePolicyPath() string {
	return filepath.Join(d.home, "state", "runtime-policy.json")
}

func (d *rootDaemon) readRuntimePolicyFile() ([]byte, error) {
	path := d.runtimePolicyPath()
	b, err := rootReadFile(path, 4096)
	if err != nil {
		return nil, err
	}
	st, err := os.Lstat(path)
	if err != nil || !rootPrivate(st) {
		return nil, errors.New("unsafe runtime policy file")
	}
	return b, nil
}

func (d *rootDaemon) publishRuntimePolicy() {
	next := d.runtimePolicy
	d.policy.config.Store(&next)
}

func (d *rootDaemon) loadRuntimePolicy() error {
	d.runtimePolicy = rootRuntimePolicy{}
	defer d.publishRuntimePolicy()
	b, err := d.readRuntimePolicyFile()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var next rootRuntimePolicy
	if err == nil {
		next, err = rootDecodeRuntimePolicy(b)
	}
	if err != nil {
		return rootError("state_invalid", "saved Root runtime policy is invalid; network capture was not restored")
	}
	d.runtimePolicy = next
	return nil
}

func (d *rootDaemon) setRuntimePolicy(next rootRuntimePolicy) (any, error) {
	next, err := rootNormalizeRuntimePolicy(next)
	if err != nil {
		return nil, err
	}
	if _, err = d.readRuntimePolicyFile(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, rootError("state_invalid", "cannot safely replace saved Root runtime policy")
	}
	encoded, _ := json.Marshal(next)
	if err = rootRuntimePolicyWrite(d.runtimePolicyPath(), encoded); err != nil {
		return nil, rootError("state_write_failed", "cannot persist Root runtime policy")
	}
	d.runtimePolicy = next
	d.publishRuntimePolicy()
	if err = d.reconcileRuntimePolicy(); err != nil {
		return nil, err
	}
	d.record(nil)
	return d.publish(), nil
}

func rootNetworkValues(values []netip.Addr) []string {
	unique := map[string]bool{}
	for _, ip := range values {
		if ip.Is4() && !ip.IsLoopback() && !ip.IsUnspecified() && !ip.IsMulticast() {
			unique[ip.String()] = true
		}
	}
	out := make([]string, 0, len(unique))
	for ip := range unique {
		out = append(out, ip)
	}
	sort.Strings(out)
	return out
}

func (n rootPhysicalNetwork) key() string {
	return "ips=" + strings.Join(rootNetworkValues(n.IPs), ",") + ";gateways=" + strings.Join(rootNetworkValues(n.Gateways), ",")
}

func (n rootPhysicalNetwork) matches(rules string) bool {
	for _, text := range strings.Split(rules, ",") {
		rule, ok := rootParseAddressRule(text)
		if !ok {
			continue
		}
		ips := n.IPs
		if rule.gateway {
			ips = n.Gateways
		}
		for _, ip := range ips {
			if rule.prefix.Contains(ip) {
				return true
			}
		}
	}
	return false
}

func (d *rootDaemon) freshPolicySample() *rootPolicySample {
	sample := d.policy.sample.Load()
	if sample == nil || time.Since(sample.At) > 2*rootPolicyPoll {
		return nil
	}
	return sample
}

func (d *rootDaemon) observeSmartNetwork() {
	if !d.runtimePolicy.SmartAutoStop {
		d.policy.overrideKey = ""
		d.policy.networkKnown, d.policy.networkMatch = false, false
		return
	}
	if d.runtimePolicy.SmartAutoStopNetworks == "" {
		d.policy.networkMatch = false
		return
	}
	sample := d.freshPolicySample()
	if sample == nil || !sample.NetworkOK {
		return // Retain the last decision and override on failed sampling.
	}
	key := sample.Network.key()
	if d.policy.networkKnown && key != d.policy.networkKey {
		d.policy.overrideKey = ""
	}
	d.policy.networkKey, d.policy.networkKnown = key, true
	d.policy.networkMatch = sample.Network.matches(d.runtimePolicy.SmartAutoStopNetworks)
}

func (d *rootDaemon) smartPolicyBlocked(desired bool) bool {
	wasAutomatic := d.policy.smartStopped || d.policy.waiting
	d.observeSmartNetwork()
	if !desired {
		d.clearAutomaticRun()
		return false
	}
	blocked := d.runtimePolicy.SmartAutoStop && d.policy.networkKnown && d.policy.networkMatch && d.policy.overrideKey != d.policy.networkKey
	d.policy.smartStopped = blocked
	// On restore with no successful sample, wait before acquiring capture.
	// A failed sample never turns an existing stopped decision into a start.
	d.policy.waiting = d.runtimePolicy.SmartAutoStop && d.runtimePolicy.SmartAutoStopNetworks != "" && !d.policy.networkKnown && !d.rt.ready
	if wasAutomatic && !blocked && !d.policy.waiting {
		d.policy.resumePending = true
	}
	return blocked || d.policy.waiting
}

func (d *rootDaemon) clearAutomaticRun() {
	d.policy.smartStopped, d.policy.waiting, d.policy.resumePending = false, false, false
	d.policy.overrideKey = ""
}

// Called before configuration changes as well as from startRuntime, so a fresh
// matching observation cannot leave old capture active during an apply.
func (d *rootDaemon) enforceRuntimePolicy(desired bool) error {
	if d.smartPolicyBlocked(desired) || !desired {
		if d.rt.ready || d.rt.networkReady || d.policy.dozeSuspended.Load() {
			return rootNetworkStop(d)
		}
	}
	return nil
}

func (d *rootDaemon) reconcileRuntimePolicy() error {
	resume := d.policy.smartStopped || d.policy.waiting || d.policy.resumePending
	if err := d.enforceRuntimePolicy(d.intent.DesiredRunning); err != nil {
		return err
	}
	if !d.intent.DesiredRunning || d.policy.smartStopped || d.policy.waiting {
		return d.updateDoze(d.intent.DesiredRunning)
	}
	if resume && !d.rt.ready {
		d.policy.resumePending = true
		if err := rootNetworkStart(d); err != nil {
			_ = rootNetworkStop(d)
			d.policy.resumePending = true
			return err
		}
		d.policy.resumePending = false
	}
	return d.updateDoze(d.intent.DesiredRunning)
}

func (d *rootDaemon) setDozeSuspended(suspended bool) error {
	d.policy.suspendMu.Lock()
	defer d.policy.suspendMu.Unlock()
	if d.policy.dozeSuspended.Load() == suspended {
		return nil
	}
	mode := 0
	if suspended {
		mode = 2 // The same shared Go Doze mode used by the VPN core.
	}
	if !rootPolicySuspend(mode) {
		return rootError("core_failed", "could not change core Doze suspension")
	}
	d.policy.dozeSuspended.Store(suspended)
	if !suspended {
		rootPolicyResumeConnections()
	}
	return nil
}

func (d *rootDaemon) updateDoze(desired bool) error {
	sample := d.freshPolicySample()
	alive := d.policy.ctx == nil || d.policy.ctx.Err() == nil
	idle := alive && d.runtimePolicy.DozeSuspend && desired && d.rt.ready && !d.rt.failed.Load() && sample != nil && sample.DozeOK && sample.DeepDoze
	if !idle {
		d.policy.idleSince = time.Time{}
		return d.setDozeSuspended(false)
	}
	if d.policy.idleSince.IsZero() {
		d.policy.idleSince = sample.At
	}
	// Confirm on a later successful observation, never by reusing a stale
	// IDLE result merely because a timer or an RPC ran again.
	if sample.At.Sub(d.policy.idleSince) >= rootPolicyPoll {
		return d.setDozeSuspended(true)
	}
	return nil
}
