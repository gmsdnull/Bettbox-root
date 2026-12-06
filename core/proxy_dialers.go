package main

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/metacubex/mihomo/common/structure"
	"github.com/metacubex/mihomo/config"
)

// User choices are applied to fresh mappings, never to downloaded source files.
func patchProxyDialers(raw *config.RawConfig, overrides map[string]string) error {
	if len(overrides) == 0 {
		return nil
	}
	dialers := map[string]string{}
	groups := map[string]map[string]any{}
	for _, proxy := range raw.Proxy {
		name, _ := proxy["name"].(string)
		front, _ := proxy["dialer-proxy"].(string)
		dialers[name] = front
	}
	for _, group := range raw.ProxyGroup {
		if name, ok := groupName(group); ok {
			groups[name] = group
		}
	}
	for name, front := range overrides {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("front proxy: empty node name")
		}
		if _, isGroup := groups[name]; isGroup || slices.Contains(protectedProxyNames, name) || name == "GLOBAL" {
			return fmt.Errorf("front proxy: %q is not a node", name)
		}
		dialers[name] = front
	}
	for name, front := range overrides {
		if front != "" && dialerReach(front, groups, dialers)[name] {
			return fmt.Errorf("front proxy: %q would create a circular dependency through %q", name, front)
		}
	}
	for _, proxy := range raw.Proxy {
		name, _ := proxy["name"].(string)
		if front, ok := overrides[name]; ok {
			proxy["dialer-proxy"] = front
		}
	}
	for _, provider := range raw.ProxyProvider {
		override, _ := provider["override"].(map[string]any)
		override = cloneMapping(override)
		override["proxy-dialers"] = maps.Clone(overrides)
		provider["override"] = override
	}
	return nil
}

// Validate a separate inline snapshot. Initializing a runtime provider would
// start its refresh loop and close live connections with the same name.
func validateProxyDialerConfig(raw *config.RawConfig, options expandOptions) error {
	candidate := *raw
	candidate.ProxyProvider = make(map[string]map[string]any, len(raw.ProxyProvider))
	decoder := structure.NewDecoder(structure.Option{TagName: "provider", WeaklyTypedInput: true})
	for name, mapping := range raw.ProxyProvider {
		schema := &expandProviderSchema{}
		if err := decoder.Decode(mapping, schema); err != nil {
			return fmt.Errorf("front proxy: provider %q: %w", name, err)
		}
		nodes, err := loadProviderProxies(schema, options)
		if err != nil {
			return fmt.Errorf("front proxy: load provider %q: %w", name, err)
		}
		candidate.ProxyProvider[name] = map[string]any{
			"type": "inline", "payload": nodes,
		}
	}
	cfg, err := config.ParseRawConfig(&candidate)
	if err != nil {
		return err
	}
	defer func() {
		for _, provider := range cfg.Providers {
			if closer, ok := provider.(interface{ Close() error }); ok {
				_ = closer.Close()
			}
		}
	}()
	return config.ValidateDialerProxies(cfg.Proxies, cfg.Providers)
}
