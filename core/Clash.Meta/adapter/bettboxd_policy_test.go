//go:build bettboxd

package adapter

import (
	"encoding/base64"
	"testing"
)

func TestBettboxRootWireGuardInlineKey(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	if err := validateBettboxDaemonProxy("wireguard", map[string]any{"private-key": key}); err != nil {
		t.Fatalf("inline WireGuard/WARP key rejected: %v", err)
	}
	for _, kind := range []string{"wireguard", "ssh"} {
		if err := validateBettboxDaemonProxy(kind, map[string]any{"private-key": "/data/adb/bettbox/state/token"}); err == nil {
			t.Fatalf("root file path accepted for %s", kind)
		}
	}
	if err := validateBettboxDaemonProxy("ssh", map[string]any{"private-key": key}); err == nil {
		t.Fatal("non-PEM SSH key may be interpreted as a local path")
	}
}
