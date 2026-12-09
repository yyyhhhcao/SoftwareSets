package media

import (
	"fmt"

	"golang.org/x/sys/windows/registry"
)

// systemProxyShape is how the user's internet settings, which Media
// Foundation's network source goes by, would send it a request for the
// loopback proxy: a manual proxy (on this machine or not) and whether its
// bypass list takes 127.0.0.1 in, a PAC script, auto-detection (WPAD). It
// names no host, for the log goes into public issues (#193, #258).
func systemProxyShape() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return "unreadable: " + err.Error()
	}
	defer k.Close()
	enabled, _, _ := k.GetIntegerValue("ProxyEnable")
	server, _, _ := k.GetStringValue("ProxyServer")
	override, _, _ := k.GetStringValue("ProxyOverride")
	pac, _, _ := k.GetStringValue("AutoConfigURL")
	detect := "unknown"
	if c, err := registry.OpenKey(k, `Connections`, registry.QUERY_VALUE); err == nil {
		if b, _, err := c.GetBinaryValue("DefaultConnectionSettings"); err == nil && len(b) > 8 {
			detect = onOff(b[8]&0x08 != 0)
		}
		c.Close()
	}
	manual := "off"
	if enabled != 0 && server != "" {
		manual = "on(" + proxyWhere(server) + ")"
	}
	return fmt.Sprintf("manual=%s bypass127=%s pac=%s autodetect=%s", manual, onOff(bypassesLoopback(override)), onOff(pac != ""), detect)
}
