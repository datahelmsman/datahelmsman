package netguard

import (
	"context"
	"errors"
	"net/netip"
	"testing"
)

func TestBlocked(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1": true, "::1": true, "10.1.2.3": true, "172.16.0.1": true, "192.168.1.1": true, "169.254.169.254": true,
		"fd00::1": true, "fe80::1": true, "100.64.0.1": true, "0.0.0.0": true, "224.0.0.1": true, "::ffff:127.0.0.1": true,
		"8.8.8.8": false, "93.184.216.34": false, "2606:4700::1111": false,
	} {
		if got := Blocked(netip.MustParseAddr(addr)); got != want {
			t.Errorf("%s: Blocked = %v, want %v", addr, got, want)
		}
	}
}

func TestCheckHostAndDial(t *testing.T) {
	if err := CheckHost(context.Background(), "127.0.0.1"); !errors.Is(err, ErrBlocked) {
		t.Errorf("literal loopback: %v", err)
	}
	if err := CheckHost(context.Background(), "localhost"); !errors.Is(err, ErrBlocked) {
		t.Errorf("localhost: %v", err)
	}
	if _, err := DialContext(context.Background(), "tcp", "127.0.0.1:9"); !errors.Is(err, ErrBlocked) {
		t.Errorf("dial loopback: %v", err)
	}
}
