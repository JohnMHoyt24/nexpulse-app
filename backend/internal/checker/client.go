package checker

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

// Limits for the outbound HTTP client.
const (
	// maxRedirects is how many redirects a check follows before giving up.
	maxRedirects = 5

	// dialTimeout bounds the TCP connect. The per-check context deadline
	// still bounds the whole request; this only stops one slow address from
	// using up the entire budget.
	dialTimeout = 5 * time.Second
)

// ErrBlockedAddress is returned when a check would connect to an address that
// monitors may not reach, such as loopback or a private network.
var ErrBlockedAddress = errors.New("destination address is not allowed")

// blockedPrefixes are ranges that netip.Addr has no predicate for but that
// must not be reachable from a monitor.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),     // "this network"; 0.x can reach localhost on some systems
	netip.MustParsePrefix("100.64.0.0/10"), // carrier-grade NAT; some clouds host metadata services here
	netip.MustParsePrefix("192.0.0.0/24"),  // IETF protocol assignments
	netip.MustParsePrefix("198.18.0.0/15"), // benchmarking networks
	netip.MustParsePrefix("240.0.0.0/4"),   // reserved, including broadcast
	netip.MustParsePrefix("64:ff9b::/96"),  // NAT64: can embed any IPv4 address, including private ones
	netip.MustParsePrefix("2002::/16"),     // 6to4: can embed any IPv4 address, including private ones
}

// IsBlockedAddr reports whether addr is one monitors must never connect to:
// loopback, private (RFC 1918 and IPv6 ULA), link-local (which includes the
// 169.254.169.254 cloud metadata address), multicast, unspecified, or one of
// blockedPrefixes.
func IsBlockedAddr(addr netip.Addr) bool {
	// Unmap first so ::ffff:127.0.0.1 is judged as 127.0.0.1.
	addr = addr.Unmap()

	if !addr.IsValid() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// blockPrivateAddrs is a net.Dialer Control hook. It runs after DNS
// resolution, just before each connect, with the IP that will actually be
// dialed.
//
// SECURITY: validate the resolved IP here, not the hostname in the URL. A
// hostname check can be bypassed by DNS rebinding (the name resolves to a
// public IP when checked and a private one when dialed) or by redirects.
// Do not move this check earlier or replace it with URL validation.
func blockPrivateAddrs(network, address string, _ syscall.RawConn) error {
	addrPort, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("parse dial address: %w", err)
	}
	if IsBlockedAddr(addrPort.Addr()) {
		return ErrBlockedAddress
	}
	return nil
}

// NewSafeClient returns the HTTP client the checker uses for monitored URLs.
// It refuses to connect to blocked addresses (see IsBlockedAddr) and follows
// at most maxRedirects redirects. Callers bound each request with a context
// deadline.
func NewSafeClient() *http.Client {
	dialer := &net.Dialer{
		Timeout: dialTimeout,
		Control: blockPrivateAddrs,
	}

	transport := &http.Transport{
		// SECURITY: never use a proxy. With a proxy the dialer would only see
		// the proxy's address, and the proxy would reach private targets for us.
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
	}

	return &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("stopped after %d redirects", maxRedirects)
			}
			return nil
		},
	}
}
