package tunnel_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/datahelmsman/datahelmsman/internal/tunnel"
	"github.com/datahelmsman/datahelmsman/internal/tunnel/tunneltest"
)

func roundTrip(t *testing.T, conn net.Conn) {
	t.Helper()
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo = %q, %v", buf, err)
	}
}

func TestDialForwardsThroughSSH(t *testing.T) {
	server := tunneltest.Start(t, "secret")
	target := tunneltest.Echo(t)
	tun := tunnel.New(server.Config("secret"))
	defer func() { _ = tun.Close() }()
	conn, err := tun.Dial(context.Background(), "tcp", target)
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, conn)
	// A second dial reuses the SSH connection.
	conn, err = tun.Dial(context.Background(), "tcp", target)
	if err != nil {
		t.Fatal(err)
	}
	roundTrip(t, conn)
}

func TestDialRefusesWrongHostKey(t *testing.T) {
	server := tunneltest.Start(t, "secret")
	cfg := server.Config("secret")
	cfg.HostKey = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	tun := tunnel.New(cfg)
	defer func() { _ = tun.Close() }()
	if _, err := tun.Dial(context.Background(), "tcp", "127.0.0.1:1"); err == nil || !errors.Is(err, tunnel.ErrHostKeyMismatch) {
		t.Fatalf("err = %v, want host key mismatch", err)
	}
}

func TestDialRefusesUnpinnedServer(t *testing.T) {
	server := tunneltest.Start(t, "secret")
	cfg := server.Config("secret")
	cfg.HostKey = ""
	tun := tunnel.New(cfg)
	defer func() { _ = tun.Close() }()
	if _, err := tun.Dial(context.Background(), "tcp", "127.0.0.1:1"); err == nil {
		t.Fatal("dial without a pinned host key succeeded")
	}
}

func TestDialRejectsWrongPassword(t *testing.T) {
	server := tunneltest.Start(t, "secret")
	tun := tunnel.New(server.Config("nope"))
	defer func() { _ = tun.Close() }()
	if _, err := tun.Dial(context.Background(), "tcp", "127.0.0.1:1"); err == nil {
		t.Fatal("wrong password accepted")
	}
}

func TestProbeReturnsTheServerFingerprint(t *testing.T) {
	server := tunneltest.Start(t, "secret")
	cfg := server.Config("secret")
	cfg.HostKey = ""
	got, err := tunnel.Probe(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got != server.Fingerprint {
		t.Fatalf("fingerprint = %q, want %q", got, server.Fingerprint)
	}
}

func TestKeyAuthentication(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg := tunnel.Config{Host: "h", User: "u", Auth: tunnel.AuthKey, PrivateKey: string(pem.EncodeToMemory(block))}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid key rejected: %v", err)
	}
	cfg.PrivateKey = "not a key"
	if err := cfg.Validate(); err == nil {
		t.Fatal("garbage key accepted")
	}
}

func TestValidate(t *testing.T) {
	good := tunnel.Config{Host: "bastion", User: "u", Auth: tunnel.AuthPassword, Password: "p"}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*tunnel.Config){
		"no host":      func(c *tunnel.Config) { c.Host = "" },
		"bad host":     func(c *tunnel.Config) { c.Host = "a b" },
		"no user":      func(c *tunnel.Config) { c.User = "" },
		"no password":  func(c *tunnel.Config) { c.Password = "" },
		"unknown auth": func(c *tunnel.Config) { c.Auth = "agent" },
		"bad port":     func(c *tunnel.Config) { c.Port = 70000 },
		"bad host key": func(c *tunnel.Config) { c.HostKey = "MD5:xx" },
	} {
		c := good
		mutate(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if good.Address() != "bastion:22" {
		t.Errorf("Address = %q", good.Address())
	}
}
