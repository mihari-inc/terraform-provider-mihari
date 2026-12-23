package acctest

import (
	"net/netip"
	"strings"
)

// HostClass is what the platform's outbound guard (integrations/safe-url.ts,
// `classifyHost`) makes of a URL's host. A fake cannot resolve DNS: names
// that would resolve to a private address (localhost, *.localhost) or not at
// all (*.local, *.internal, single-label names) are told by name instead.
type HostClass int

const (
	HostPublic HostClass = iota
	// HostPrivate is a private, loopback, link-local or otherwise reserved
	// IP address (IPv4-mapped IPv6 addresses included).
	HostPrivate
	// HostLoopbackName is localhost or a name under it.
	HostLoopbackName
	// HostUnresolvable is a name that resolves nowhere on the internet.
	HostUnresolvable
)

var privateNets = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/3"), netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("::1/128"), netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"), netip.MustParsePrefix("ff00::/8"),
}

// ClassifyHost classifies a URL's host (u.Hostname()), case ignored.
func ClassifyHost(host string) HostClass {
	host = strings.ToLower(host)
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap().WithZone("")
		for _, p := range privateNets {
			if p.Contains(addr) {
				return HostPrivate
			}
		}
		return HostPublic
	}
	switch {
	case host == "localhost" || strings.HasSuffix(host, ".localhost"):
		return HostLoopbackName
	case strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || !strings.Contains(host, "."):
		return HostUnresolvable
	}
	return HostPublic
}
