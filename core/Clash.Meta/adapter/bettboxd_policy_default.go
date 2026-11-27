//go:build !bettboxd

package adapter

func validateBettboxDaemonProxy(_ string, _ map[string]any) error { return nil }
