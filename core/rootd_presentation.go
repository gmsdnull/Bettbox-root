//go:build bettboxd

package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"core/rootcontrol"
	"core/state"
	"core/toolbox"
)

// UI statistics preferences are intentionally separate from Android VPN state.
// Applying them cannot start listeners, change capture, or control the daemon.
type rootPresentationState struct {
	OnlyStatisticsProxy bool                      `json:"only-statistics-proxy"`
	CurrentProfileName  string                    `json:"current-profile-name"`
	TrafficStats        state.TrafficStatsOptions `json:"traffic-stats"`
}

func validRootPresentationState(settings rootPresentationState) bool {
	return len(settings.CurrentProfileName) <= 512 &&
		settings.TrafficStats.RetentionDays >= 1 && settings.TrafficStats.RetentionDays <= 365 &&
		settings.TrafficStats.TzOffset >= -840 && settings.TrafficStats.TzOffset <= 840
}

func (d *rootDaemon) applyPresentationState(settings rootPresentationState) {
	if d.intent.ProfileName != "" {
		settings.CurrentProfileName = d.intent.ProfileName
	}
	state.CurrentState.OnlyStatisticsProxy = settings.OnlyStatisticsProxy
	state.CurrentState.CurrentProfileName = settings.CurrentProfileName
	state.CurrentState.TrafficStats = settings.TrafficStats
	toolbox.ConfigureTrafficStats(settings.TrafficStats, settings.CurrentProfileName)
}

func (d *rootDaemon) loadPresentationState() error {
	data, err := rootReadFile(filepath.Join(d.home, "state", "presentation.json"), 4096)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var settings rootPresentationState
	if err != nil || rootcontrol.Decode(data, &settings) != nil || !validRootPresentationState(settings) {
		return rootError("state_invalid", "saved statistics preferences are invalid")
	}
	d.applyPresentationState(settings)
	return nil
}

func (d *rootDaemon) setPresentationState(data json.RawMessage) (any, error) {
	var settings rootPresentationState
	if rootcontrol.Decode(data, &settings) != nil || !validRootPresentationState(settings) {
		return nil, rootError("bad_request", "invalid statistics preferences")
	}
	if d.intent.ProfileName != "" {
		settings.CurrentProfileName = d.intent.ProfileName
	}
	encoded, _ := json.Marshal(settings)
	if err := rootAtomicWrite(filepath.Join(d.home, "state", "presentation.json"), encoded); err != nil {
		return nil, rootError("state_write_failed", "could not persist statistics preferences")
	}
	d.applyPresentationState(settings)
	return true, nil
}
