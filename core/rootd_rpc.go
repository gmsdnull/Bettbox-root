//go:build bettboxd

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"core/rootcontrol"
	"github.com/metacubex/mihomo/adapter/outboundgroup"
	"github.com/metacubex/mihomo/tunnel"
)

var rootEventSink atomic.Pointer[rootEvents]

type rootEvents struct {
	mu     sync.Mutex
	queues map[chan rootcontrol.Event]struct{}
}

func sendMessage(m Message) {
	if !rootPresentationEvent(string(m.Type)) {
		return
	}
	if bus := rootEventSink.Load(); bus != nil {
		bus.mu.Lock()
		defer bus.mu.Unlock()
		for q := range bus.queues {
			select {
			case q <- rootcontrol.Event{Type: string(m.Type), Data: m.Data}:
			default:
			}
		}
	}
}

func (r ActionResult) send() {
	if r.reply != nil {
		r.reply(r)
	}
}

func rootCapabilities() []string {
	return append([]string{"hello", "status", "validateConfig", "applyConfig", "start", "stop", "setMode", "setNetwork", "getNetworkOptions", "setNetworkOptions", "getRuntimePolicy", "setRuntimePolicy", "setPresentationState", "subscribeLogs", "getMode", "changeProxy"}, rootActionCapabilities()...)
}

func (d *rootDaemon) accept(ctx context.Context, ln net.Listener) error {
	limit := make(chan struct{}, 16)
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		select {
		case limit <- struct{}{}:
			go func() {
				defer func() { <-limit; _ = c.Close() }()
				stop := context.AfterFunc(ctx, func() { _ = c.Close() })
				defer stop()
				d.handleConnection(ctx, c)
			}()
		default:
			_ = c.Close()
		}
	}
}

func (d *rootDaemon) handleConnection(ctx context.Context, c net.Conn) {
	token, err := rootToken(d.home, false, false)
	if err != nil {
		return
	}
	key, _ := hex.DecodeString(token)
	s, req, err := rootcontrol.Accept(c, key)
	if err != nil {
		return
	}
	if req.Method == "subscribeLogs" && rootNoData(req.Data) {
		d.subscribe(ctx, s, token)
		return
	}
	timed, cancel := context.WithTimeout(ctx, rootcontrol.RequestTimeout)
	defer cancel()
	data, err := d.rpc(timed, req)
	_ = s.Send(rootcontrol.Response{OK: err == nil, Data: data, Error: rootPublicError(err)})
}

func (d *rootDaemon) subscribe(ctx context.Context, s *rootcontrol.Session, token string) {
	q := make(chan rootcontrol.Event, 32)
	d.events.mu.Lock()
	if len(d.events.queues) >= 4 {
		d.events.mu.Unlock()
		_ = s.Send(rootcontrol.Response{Error: rootPublicError(rootError("busy", "too many log subscribers"))})
		return
	}
	if d.events.queues == nil {
		d.events.queues = make(map[chan rootcontrol.Event]struct{})
	}
	d.events.queues[q] = struct{}{}
	d.events.mu.Unlock()
	defer func() { d.events.mu.Lock(); delete(d.events.queues, q); d.events.mu.Unlock() }()
	if s.Send(rootcontrol.Response{OK: true, Data: true}) != nil {
		return
	}
	done := make(chan struct{})
	go func() { var one [1]byte; _, _ = s.Conn.Read(one[:]); close(done) }()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		var event rootcontrol.Event
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case event = <-q:
		case <-heartbeat.C:
			if t, err := rootToken(d.home, false, false); err != nil || t != token {
				return
			}
			event = rootcontrol.Event{Type: "heartbeat"}
		}
		if s.Send(rootcontrol.Response{OK: true, Event: &event}) != nil {
			return
		}
	}
}

func rootNoData(raw json.RawMessage) bool {
	return len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func (d *rootDaemon) rpc(ctx context.Context, req rootcontrol.Request) (value any, err error) {
	defer func() {
		if recover() != nil {
			value = nil
			err = rootError("core_failed", "Mihomo operation could not complete")
		}
	}()
	if rootNoData(req.Data) {
		switch req.Method {
		case "hello":
			return rootMetadata(), nil
		case "status":
			return d.snapshot.Load(), nil
		}
	}
	if rootConcurrentAction(req.Method) {
		return rootAction(ctx, req)
	}
	var nextPolicy *rootRuntimePolicy
	if req.Method == "setRuntimePolicy" {
		policy, decodeErr := rootDecodeRuntimePolicy(req.Data)
		if decodeErr != nil {
			return nil, decodeErr
		}
		nextPolicy = &policy
	}
	// Fixed system reads may wait for Android: always sample outside d.op.
	d.samplePolicyForRequest(ctx, req.Method, nextPolicy)
	select {
	case d.op <- struct{}{}:
		defer func() { <-d.op }()
	case <-ctx.Done():
		return nil, rootError("timeout", "control operation timed out")
	case <-time.After(2 * time.Second):
		return nil, rootError("busy", "Bettbox is applying another operation")
	}
	defer func() {
		switch req.Method {
		case "applyConfig", "start", "stop", "setMode", "setNetwork", "setNetworkOptions", "setRuntimePolicy", "changeProxy":
			d.record(err)
			d.publish()
		}
	}()
	switch req.Method {
	case "getRuntimePolicy":
		if !rootNoData(req.Data) {
			return nil, rootError("bad_request", "unexpected parameters")
		}
		return d.runtimePolicy, nil
	case "setRuntimePolicy":
		done := d.watchOperation()
		defer done()
		return d.setRuntimePolicy(*nextPolicy)
	case "getNetworkOptions":
		if !rootNoData(req.Data) {
			return nil, rootError("bad_request", "unexpected parameters")
		}
		if d.networkOptions.MTU == 0 {
			return defaultRootNetworkOptions(), nil
		}
		return rootCloneNetworkOptions(d.networkOptions), nil
	case "setNetworkOptions":
		var options rootNetworkOptions
		if rootcontrol.Decode(req.Data, &options) != nil {
			return nil, rootError("bad_request", "invalid Root network settings")
		}
		done := d.watchOperation()
		defer done()
		return d.setNetworkOptions(options)
	case "setPresentationState":
		return d.setPresentationState(req.Data)
	case "sideLoadExternalProvider":
		return d.sideLoadProvider(ctx, req)
	case "validateConfig", "applyConfig":
		var p rootPayload
		if len(req.Data) == 0 || rootcontrol.Decode(req.Data, &p) != nil {
			return nil, rootError("bad_request", "expected configuration object")
		}
		done := d.watchOperation()
		defer done()
		return d.apply(p, req.Method == "validateConfig")
	case "start", "stop":
		if !rootNoData(req.Data) {
			return nil, rootError("bad_request", "unexpected parameters")
		}
		done := d.watchOperation()
		defer done()
		if req.Method == "start" {
			err = d.start()
		} else {
			err = d.stop()
		}
		if err != nil {
			return nil, err
		}
		d.record(nil)
		return d.publish(), nil
	case "setNetwork":
		var mode string
		if json.Unmarshal(req.Data, &mode) != nil || !validRootNetwork(mode) {
			return nil, rootError("bad_request", "network mode must be tproxy or tun")
		}
		done := d.watchOperation()
		defer done()
		if _, err := d.setNetwork(mode); err != nil {
			return nil, err
		}
		return d.publish(), nil
	case "setMode":
		var mode string
		if json.Unmarshal(req.Data, &mode) != nil || !validRootMode(mode) {
			return nil, rootError("bad_request", "mode must be rule, global or direct")
		}
		if d.intent.Revision == 0 {
			return nil, rootError("config_missing", "apply a configuration before setting its mode")
		}
		next := d.intent
		next.Mode = mode
		if err := d.persist(next); err != nil {
			return nil, err
		}
		d.intent = next
		if d.rt.prepared != nil {
			rootSelect(d.rt.prepared.cfg, next)
		}
		d.record(nil)
		return d.publish(), nil
	case "getMode":
		if rootNoData(req.Data) {
			return d.intent.Mode, nil
		}
		return nil, rootError("bad_request", "unexpected parameters")
	case "changeProxy":
		return d.changeProxy(req.Data)
	default:
		return rootAction(ctx, req)
	}
}

func (d *rootDaemon) apply(p rootPayload, validate bool) (any, error) {
	return d.applyWithStart(p, validate, false)
}

func (d *rootDaemon) applyWithStart(p rootPayload, validate, autoStart bool) (any, error) {
	if p.ExpectedRevision != nil && *p.ExpectedRevision != d.intent.Revision {
		return nil, rootError("revision_conflict", "configuration changed; refresh status before applying")
	}
	slot, prepared, err := d.stage(p)
	if err != nil {
		return nil, err
	}
	commit := false
	defer func() {
		if !commit {
			_ = os.RemoveAll(d.slotDir(slot))
		}
	}()
	if validate {
		closeRootProviders(prepared.cfg)
		return true, nil
	}
	prev := d.intent
	wasRunning := d.rt.ready
	wasAutomatic := d.policy.smartStopped || d.policy.waiting || d.policy.resumePending
	next := rootIntent{Slot: slot, Revision: prev.Revision + 1, DesiredRunning: prev.DesiredRunning || autoStart, ProfileID: p.ProfileID, ProfileName: p.ProfileName, Network: prev.Network,
		Mode: prepared.cfg.General.Mode.String(), Selected: maps.Clone(p.Selected)}
	if next.Selected == nil {
		next.Selected = map[string]string{}
	}
	if prev.Revision > 0 && prev.ProfileID == next.ProfileID {
		maps.Copy(next.Selected, prev.Selected)
		next.Mode = prev.Mode
	}
	if err = d.enforceRuntimePolicy(next.DesiredRunning); err == nil {
		err = d.updateCore(prepared, next)
	}
	if err == nil {
		next.Selected = rootSelection(prepared.cfg, next.Selected)
		if next.DesiredRunning {
			err = d.startRuntimeFor(next)
		}
	}
	if err == nil {
		err = d.persist(next)
	}
	if err != nil {
		// Opening the candidate clears resumePending. If it then fails to
		// commit, preserve the old automatic pause's recovery intent.
		if prev.DesiredRunning && wasAutomatic {
			d.policy.resumePending = true
		}
		if previousErr := d.rollback(prev, wasRunning); previousErr != nil {
			return nil, rootError("rollback_failed", "configuration failed and previous runtime could not be resumed: "+rootPublicError(previousErr).Code)
		}
		return nil, err
	}
	commit = true
	d.intent = next
	d.pruneSlots()
	d.record(nil)
	sendMessage(Message{Type: GroupsChangedMessage})
	return d.publish(), nil
}

func (d *rootDaemon) rollback(prev rootIntent, wasRunning bool) error {
	d.intent = prev
	if prev.Slot != "" {
		err := d.hydrate()
		if err == nil && wasRunning {
			err = d.startRuntime()
		}
		if err == nil && !wasRunning {
			err = d.stopRuntime()
		}
		if err == nil {
			return nil
		}
		_ = d.stopRuntime()
		return err
	}
	if d.rt.prepared != nil {
		closeRootProviders(d.rt.prepared.cfg)
		d.rt.prepared = nil
	}
	return d.stopRuntime()
}

func (d *rootDaemon) start() error {
	if d.intent.Slot == "" {
		return rootError("config_missing", "apply a configuration before starting")
	}
	// Only a start explicitly issued while stopped on this same network may
	// override its rule. A repeated start after a network change must not grant
	// a new override merely because the new observation also matches.
	wasSmartStopped, stoppedKey := d.policy.smartStopped, d.policy.networkKey
	oldOverride := d.policy.overrideKey
	d.observeSmartNetwork()
	sample := d.freshPolicySample()
	if wasSmartStopped && sample != nil && sample.NetworkOK && d.policy.networkKnown && stoppedKey == d.policy.networkKey && d.policy.networkMatch {
		d.policy.overrideKey = d.policy.networkKey
	}
	previous := d.intent
	next := previous
	next.DesiredRunning = true
	if !d.rt.ready || d.rt.failed.Load() {
		if err := d.hydrate(); err != nil {
			d.policy.overrideKey = oldOverride
			return err
		}
	}
	if err := d.startRuntimeFor(next); err != nil {
		_ = d.stopRuntime()
		d.policy.overrideKey = oldOverride
		if !previous.DesiredRunning {
			d.clearAutomaticRun()
		}
		return err
	}
	if err := d.persist(next); err != nil {
		_ = d.stopRuntime()
		d.policy.overrideKey = oldOverride
		if !previous.DesiredRunning {
			d.clearAutomaticRun()
		}
		return err
	}
	d.intent = next
	return nil
}

func (d *rootDaemon) stop() error {
	next := d.intent
	next.DesiredRunning = false
	// Clear in-memory recovery even if a full disk prevents persisting stop.
	d.intent = next
	d.clearAutomaticRun()
	var saveErr error
	if next.Revision != 0 {
		saveErr = d.persist(next)
	}
	stopErr := d.stopRuntime()
	if saveErr != nil {
		return saveErr
	}
	return stopErr
}

func (d *rootDaemon) changeProxy(raw json.RawMessage) (any, error) {
	var body string
	var p ChangeProxyParams
	if json.Unmarshal(raw, &body) != nil || len(body) > 4096 || rootcontrol.Decode([]byte(body), &p) != nil || p.GroupName == nil || p.ProxyName == nil || !rootLabel(*p.GroupName) || (*p.ProxyName != "" && !rootLabel(*p.ProxyName)) {
		return nil, rootError("bad_request", "invalid group or proxy name")
	}
	group, node := *p.GroupName, *p.ProxyName
	if d.intent.Revision == 0 {
		return nil, rootError("config_missing", "apply a configuration before selecting a proxy")
	}
	if d.rt.prepared == nil {
		if err := d.hydrate(); err != nil {
			return nil, err
		}
	}
	out, _, ok := proxyGroupOf(tunnel.Proxies()[group])
	if !ok {
		return nil, rootError("bad_request", "proxy group not found")
	}
	selector, ok := out.ProxyAdapter.(outboundgroup.SelectAble)
	if !ok {
		return nil, rootError("bad_request", "proxy group does not support manual selection")
	}
	next := rootCloneIntent(d.intent)
	if next.Selected == nil {
		next.Selected = map[string]string{}
	}
	if node == "" {
		selector.ForceSet("")
		delete(next.Selected, group)
	} else {
		if err := selector.Set(node); err != nil {
			return nil, rootError("bad_request", "proxy is not a member of this group")
		}
		next.Selected[group] = node
	}
	if err := d.persist(next); err != nil {
		selector.ForceSet(d.intent.Selected[group])
		return nil, err
	}
	d.intent = next
	sendMessage(Message{Type: GroupsChangedMessage})
	return "", nil // legacy changeProxy result
}

// setNetwork switches between TPROXY and TUN. The old runtime is always torn
// down before the new one is opened, so no rule can outlive the device or
// socket it pointed at.
func (d *rootDaemon) setNetwork(mode string) (any, error) {
	if d.network == "" {
		return nil, rootError("network_unavailable", "capture modes require the module network script")
	}
	if err := d.enforceRuntimePolicy(d.intent.DesiredRunning); err != nil {
		return nil, err
	}
	prev := d.intent
	if d.networkMode() == mode {
		return d.publish(), nil
	}
	wasRunning := d.rt.ready
	if err := d.stopRuntime(); err != nil {
		return nil, err
	}
	d.intent.Network = mode
	var err error
	if wasRunning {
		err = d.startRuntime()
	}
	if err == nil && prev.Revision > 0 {
		err = d.persist(d.intent)
	}
	if err != nil {
		cleanupErr := d.stopRuntime()
		d.intent = prev
		if cleanupErr != nil {
			return nil, rootError("rollback_failed", "could not remove the new capture rules")
		}
		if wasRunning {
			if restoreErr := d.startRuntime(); restoreErr != nil {
				_ = d.stopRuntime()
				return nil, rootError("rollback_failed", "could not restore the previous capture mode")
			}
		}
		return nil, err
	}
	d.record(nil)
	if err := d.reconcileRuntimePolicy(); err != nil {
		return nil, err
	}
	return d.publish(), nil
}
