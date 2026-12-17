// Package netguard keeps a multi-user server from being used to reach its
// own network: connections to loopback, private, link-local and similar
// addresses are refused unless the operator allows them. The check runs on
// the resolved address of every dial, so a name that changes its answer
// between saving and connecting gains nothing.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
	"time"
)

// ErrBlocked reports an address that is not allowed.
var ErrBlocked = errors.New("address is in a private or local network, which this server does not connect to (set DATAHELMSMAN_ALLOW_PRIVATE=1 to allow it)")

var carrierGrade = netip.MustParsePrefix("100.64.0.0/10")

// Blocked reports whether the address is loopback, private, link-local,
// multicast, unspecified or carrier-grade NAT.
func Blocked(addr netip.Addr) bool {
	addr = addr.Unmap()
	return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() || addr.IsUnspecified() || carrierGrade.Contains(addr)
}

// CheckHost resolves host and fails when any of its addresses is blocked.
// A name that does not resolve passes: the dial will fail on its own, and
// the dial-time check covers whatever it resolves to then.
func CheckHost(ctx context.Context, host string) error {
	if addr, err := netip.ParseAddr(host); err == nil {
		if Blocked(addr) {
			return fmt.Errorf("%q: %w", host, ErrBlocked)
		}
		return nil
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil
	}
	for _, ip := range ips {
		if Blocked(ip) {
			return fmt.Errorf("%q: %w", host, ErrBlocked)
		}
	}
	return nil
}

func control(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	if Blocked(addr) {
		return fmt.Errorf("%s: %w", host, ErrBlocked)
	}
	return nil
}

// DialContext dials like net.Dialer but refuses blocked addresses, checked
// on the address actually used.
func DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	d := net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: control}
	return d.DialContext(ctx, network, address)
}
