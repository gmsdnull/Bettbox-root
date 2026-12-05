//go:build bettboxd

package main

import (
	"testing"

	"github.com/metacubex/mihomo/component/resolver"
)

type rootRecoveryResolver struct {
	resolver.Resolver
	clears, resets int
}

func (r *rootRecoveryResolver) ClearCache()      { r.clears++ }
func (r *rootRecoveryResolver) ResetConnection() { r.resets++ }

func TestRootNetworkRecoveryClearsSystemCacheOnWake(t *testing.T) {
	oldDefault, oldSystem := resolver.DefaultResolver, resolver.SystemResolver
	oldSuspend := rootPolicySuspend
	t.Cleanup(func() {
		resolver.DefaultResolver, resolver.SystemResolver = oldDefault, oldSystem
		rootPolicySuspend = oldSuspend
	})
	configured, system := &rootRecoveryResolver{}, &rootRecoveryResolver{}
	resolver.DefaultResolver, resolver.SystemResolver = configured, system
	rootPolicySuspend = func(int) bool { return true }
	d := &rootDaemon{dnsRefresh: make(chan struct{}, 1)}
	if err := d.setDozeSuspended(true); err != nil {
		t.Fatal(err)
	}
	if configured.clears != 0 || system.clears != 0 {
		t.Fatal("entering Doze unexpectedly reset DNS")
	}
	if err := d.setDozeSuspended(false); err != nil {
		t.Fatal(err)
	}
	for _, got := range []*rootRecoveryResolver{configured, system} {
		if got.clears != 1 || got.resets != 1 {
			t.Fatalf("wake retained cached answers or transports: %+v", got)
		}
	}
	if err := d.setDozeSuspended(false); err != nil {
		t.Fatal(err)
	}
	if system.clears != 1 {
		t.Fatal("repeated status triggered another reset")
	}
	select {
	case <-d.dnsRefresh:
	default:
		t.Fatal("wake did not request current system DNS")
	}
}

func TestRootNetworkRecoveryQueuedAndStoppedIntent(t *testing.T) {
	d, _ := rootPolicyTestDaemon(t)
	d.policy.wake = make(chan struct{}, 1)
	oldReset := rootRuntimeResetNetwork
	t.Cleanup(func() { rootRuntimeResetNetwork = oldReset })
	resets := 0
	rootRuntimeResetNetwork = func() { resets++ }
	d.signalNetworkRecovery()
	d.checkRuntime()
	if resets != 0 || d.rt.ready || d.intent.DesiredRunning {
		t.Fatal("network change started a manually stopped runtime")
	}
	if err := d.start(); err != nil {
		t.Fatal(err)
	}
	if resets != 1 {
		t.Fatalf("manual start did not reset stale state: %d", resets)
	}
	d.op <- struct{}{}
	d.signalNetworkRecovery()
	d.signalNetworkRecovery()
	d.pollRuntime()
	if resets != 1 {
		t.Fatal("network sampler mutated a busy runtime")
	}
	<-d.op
	d.pollRuntime()
	d.pollRuntime()
	if resets != 2 || d.rt.networkGeneration != d.networkRecovery.Load() {
		t.Fatalf("network changes were lost or repeatedly reset: %d", resets)
	}
	rootRuntimeResetNetwork = func() { resets++; d.signalNetworkRecovery() }
	d.signalNetworkRecovery()
	d.pollRuntime()
	if d.rt.networkGeneration == d.networkRecovery.Load() {
		t.Fatal("change arriving during recovery was consumed without being handled")
	}
	rootRuntimeResetNetwork = func() { resets++ }
	d.pollRuntime()
	if d.rt.networkGeneration != d.networkRecovery.Load() {
		t.Fatal("pending change was not retried")
	}
}
