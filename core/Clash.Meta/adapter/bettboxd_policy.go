//go:build bettboxd

package adapter

import (
	"encoding/base64"
	"errors"
	"strings"
)

// Provider nodes pass through ParseProxy as well. Do not let an untrusted
// subscription enable local stateful overlays or read a key from a root path.
func validateBettboxDaemonProxy(kind string, mapping map[string]any) error {
	switch kind {
	case "ss", "ssr", "socks5", "http", "vmess", "vless", "snell", "trojan", "hysteria", "hysteria2", "wireguard", "tuic", "shadowquic", "gost-relay", "direct", "dns", "reject", "rematch", "ssh", "mieru", "anytls", "sudoku", "masque", "trusttunnel":
	default:
		return errors.New("proxy type not supported in Bettbox Root mode")
	}
	return validateBettboxDaemonProxyOptions(kind, mapping)
}

func validateBettboxDaemonProxyOptions(kind string, values any) error {
	switch values := values.(type) {
	case map[string]any:
		for key, v := range values {
			normalized := strings.ReplaceAll(strings.ToLower(key), "_", "-")
			switch normalized {
			case "routing-mark", "interface-name", "state-dir", "private-key-file", "certificate-file", "ca-file", "config-file":
				return errors.New("host routing and file options are unsupported in Bettbox Root mode")
			case "private-key", "certificate", "client-cert", "client-key", "ca", "server-ca":
				// TLS may use PEM or inline data. Public/private WireGuard keys
				// are base64. The SSH implementation falls back to reading paths.
				if s, ok := v.(string); ok && s != "" && !strings.HasPrefix(s, "-----BEGIN ") {
					if kind == "wireguard" && normalized == "private-key" {
						if decoded, err := base64.StdEncoding.DecodeString(s); err == nil && len(decoded) == 32 {
							continue
						}
					}
					return errors.New("only inline PEM is supported for certificate/key options in Bettbox Root mode")
				}
			default:
				if err := validateBettboxDaemonProxyOptions(kind, v); err != nil {
					return err
				}
			}
		}
	case []any:
		for _, v := range values {
			if err := validateBettboxDaemonProxyOptions(kind, v); err != nil {
				return err
			}
		}
	}
	return nil
}
