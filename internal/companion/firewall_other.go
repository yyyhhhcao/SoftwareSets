//go:build !windows

package companion

import "context"

// FirewallAllowed is true where MyDouyin adds no firewall rule: macOS asks
// on its own the first time the service listens.
func FirewallAllowed(context.Context) (bool, error) { return true, nil }

// AllowFirewall has nothing to do outside Windows.
func AllowFirewall(context.Context) error { return nil }
