//go:build bettboxd

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"core/rootcontrol"
)

// Providers live in daemon-owned slots. The app sends content, never a path
// that a privileged process should trust or a /data/adb path it should open.
func (d *rootDaemon) sideLoadProvider(ctx context.Context, req rootcontrol.Request) (any, error) {
	value, err := rootActionData(sideLoadExternalProviderMethod, req.Data)
	if err != nil {
		return nil, err
	}
	var params map[string]string
	_ = json.Unmarshal([]byte(value.(string)), &params)
	runLock.Lock()
	provider, ok := externalProviders[params["providerName"]]
	var target string
	if ok {
		if info, infoErr := toExternalProvider(provider); infoErr == nil {
			target = info.Path
		}
	}
	runLock.Unlock()
	if !ok || target == "" || d.intent.Slot == "" {
		return nil, rootError("provider_missing", "select an existing file or HTTP provider")
	}
	slot := d.slotDir(d.intent.Slot)
	relative, err := filepath.Rel(slot, target)
	if err != nil || relative == "." || filepath.IsAbs(relative) || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return nil, rootError("path_forbidden", "provider cache is outside the active slot")
	}
	for current := target; current != slot; current = filepath.Dir(current) {
		info, statErr := os.Lstat(current)
		if statErr == nil && info.Mode()&os.ModeSymlink != 0 {
			return nil, rootError("path_forbidden", "provider cache must not use symbolic links")
		}
		if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
			return nil, rootError("provider_failed", "provider cache is not accessible")
		}
	}
	previous, readErr := rootReadFile(target, rootMaxYAML)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return nil, rootError("provider_failed", "provider cache could not be saved")
	}
	if err := rootPrivateDir(filepath.Dir(target)); err != nil {
		return nil, rootError("provider_failed", "provider directory is not private")
	}
	if err := rootAtomicWrite(target, []byte(params["data"])); err != nil {
		return nil, rootError("provider_failed", "provider content could not be saved")
	}
	result, err := rootAction(ctx, req)
	if message, _ := result.(string); err != nil || message != "" {
		if readErr == nil {
			_ = rootAtomicWrite(target, previous)
		} else {
			_ = os.Remove(target)
		}
		return nil, rootError("provider_failed", "provider content was rejected; the previous cache was restored")
	}
	return result, nil
}
