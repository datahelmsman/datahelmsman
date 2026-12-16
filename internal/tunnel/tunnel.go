// Package tunnel reaches database servers through an SSH jump host. It runs
// inside the process (golang.org/x/crypto/ssh): no ssh binary, no local
// listening port, nothing to install. The database drivers take Dial as their
// dialer, so every connection they open travels through the SSH connection.
package tunnel

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Authentication methods.
const (
	AuthPassword = "password"
	AuthKey      = "key"
)

// Config describes the SSH server and how to sign in. It is a secret and is
// stored sealed; never render it.
type Config struct {
	Host string `json:"host"`
	Port int    `json:"port,omitempty"`
	User string `json:"user"`
	// Auth is AuthPassword or AuthKey.
	Auth       string `json:"auth"`
	Password   string `json:"password,omitempty"`
	PrivateKey string `json:"private_key,omitempty"` // PEM
	Passphrase string `json:"passphrase,omitempty"`
	// HostKey is the expected SHA256 fingerprint of the server key
	// ("SHA256:..."). Connections to a server with another key are refused.
	HostKey string `json:"host_key,omitempty"`
}

// Address returns host:port with the default port 22.
func (c Config) Address() string {
	port := c.Port
	if port == 0 {
		port = 22
	}
	return net.JoinHostPort(c.Host, strconv.Itoa(port))
}

// Validate checks the fields that can be checked without connecting.
func (c Config) Validate() error {
	switch {
	case strings.TrimSpace(c.Host) == "" || strings.ContainsAny(c.Host, " /\\@"):
		return errors.New("ssh: host is required")
	case c.Port < 0 || c.Port > 65535:
		return errors.New("ssh: port must be between 1 and 65535")
	case strings.TrimSpace(c.User) == "":
		return errors.New("ssh: user is required")
	}
	switch c.Auth {
	case AuthPassword:
		if c.Password == "" {
			return errors.New("ssh: password is required")
		}
	case AuthKey:
		if _, err := c.signer(); err != nil {
			return err
		}
	default:
		return errors.New("ssh: choose password or key authentication")
	}
	if c.HostKey != "" && !strings.HasPrefix(c.HostKey, "SHA256:") {
		return errors.New("ssh: host key fingerprint must be a SHA256 fingerprint")
	}
	return nil
}

func (c Config) signer() (ssh.Signer, error) {
	pem := []byte(c.PrivateKey)
	if len(pem) == 0 {
		return nil, errors.New("ssh: private key is required")
	}
	var (
		signer ssh.Signer
		err    error
	)
	if c.Passphrase != "" {
		signer, err = ssh.ParsePrivateKeyWithPassphrase(pem, []byte(c.Passphrase))
	} else {
		signer, err = ssh.ParsePrivateKey(pem)
	}
	if err != nil {
		return nil, fmt.Errorf("ssh: private key: %w", err)
	}
	return signer, nil
}

func (c Config) clientConfig(hostKey ssh.HostKeyCallback) (*ssh.ClientConfig, error) {
	cfg := &ssh.ClientConfig{User: c.User, HostKeyCallback: hostKey, Timeout: 10 * time.Second}
	switch c.Auth {
	case AuthPassword:
		cfg.Auth = []ssh.AuthMethod{ssh.Password(c.Password)}
	case AuthKey:
		signer, err := c.signer()
		if err != nil {
			return nil, err
		}
		cfg.Auth = []ssh.AuthMethod{ssh.PublicKeys(signer)}
	default:
		return nil, errors.New("ssh: unknown authentication method")
	}
	return cfg, nil
}

// Fingerprint formats a host key like "ssh-keygen -l" does.
func Fingerprint(key ssh.PublicKey) string {
	sum := sha256.Sum256(key.Marshal())
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// ErrHostKeyMismatch reports a server whose key differs from the pinned one.
var ErrHostKeyMismatch = errors.New("ssh: host key does not match the saved fingerprint")

// Probe connects without verifying the server key and returns its
// fingerprint, so the caller can pin it when the connection is saved.
func Probe(ctx context.Context, c Config) (string, error) {
	var seen string
	cfg, err := c.clientConfig(func(_ string, _ net.Addr, key ssh.PublicKey) error {
		seen = Fingerprint(key)
		return nil
	})
	if err != nil {
		return "", err
	}
	client, err := dialSSH(ctx, c.Address(), cfg)
	if err != nil {
		return "", err
	}
	_ = client.Close()
	return seen, nil
}

// Tunnel is one lazily opened SSH connection that forwards dials. It
// reconnects when the connection dropped.
type Tunnel struct {
	cfg Config

	mu     sync.Mutex
	client *ssh.Client
	closed bool
}

// New returns a tunnel; nothing is connected until the first Dial.
func New(c Config) *Tunnel { return &Tunnel{cfg: c} }

// Dial opens a connection to addr as seen from the SSH server. Its signature
// matches the dialers of the database drivers.
func (t *Tunnel) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, fmt.Errorf("ssh tunnel: network %q is not supported", network)
	}
	for attempt := 0; ; attempt++ {
		client, err := t.connection(ctx)
		if err != nil {
			return nil, err
		}
		conn, err := dialThrough(ctx, client, addr)
		if err == nil {
			return conn, nil
		}
		var open *ssh.OpenChannelError
		if attempt == 0 && !errors.As(err, &open) && ctx.Err() == nil {
			t.reset(client) // the SSH connection is gone; reconnect once
			continue
		}
		return nil, fmt.Errorf("ssh tunnel to %s: %w", addr, err)
	}
}

// Client returns the SSH connection itself, for protocols that run inside it
// (SFTP). It is opened on first use and shared with Dial.
func (t *Tunnel) Client(ctx context.Context) (*ssh.Client, error) { return t.connection(ctx) }

// DialContext adapts Dial to interfaces that expect a method of that name.
func (t *Tunnel) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return t.Dial(ctx, network, addr)
}

func dialThrough(ctx context.Context, client *ssh.Client, addr string) (net.Conn, error) {
	type result struct {
		conn net.Conn
		err  error
	}
	done := make(chan result, 1)
	go func() {
		conn, err := client.Dial("tcp", addr)
		done <- result{conn, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			return nil, r.err
		}
		return withDeadlines(r.conn), nil
	case <-ctx.Done():
		go func() {
			if r := <-done; r.conn != nil {
				_ = r.conn.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

func (t *Tunnel) connection(ctx context.Context) (*ssh.Client, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, errors.New("ssh tunnel is closed")
	}
	if t.client != nil {
		return t.client, nil
	}
	cfg, err := t.cfg.clientConfig(t.verify)
	if err != nil {
		return nil, err
	}
	client, err := dialSSH(ctx, t.cfg.Address(), cfg)
	if err != nil {
		return nil, err
	}
	t.client = client
	go t.keepAlive(client)
	return client, nil
}

// verify pins the host key. A tunnel without a pinned key refuses to connect:
// trusting whatever answers would defeat the point of the tunnel.
func (t *Tunnel) verify(_ string, _ net.Addr, key ssh.PublicKey) error {
	if t.cfg.HostKey == "" {
		return errors.New("ssh: no host key fingerprint saved for this connection")
	}
	if Fingerprint(key) != t.cfg.HostKey {
		return ErrHostKeyMismatch
	}
	return nil
}

func (t *Tunnel) reset(client *ssh.Client) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.client == client {
		t.client = nil
	}
	_ = client.Close()
}

func (t *Tunnel) keepAlive(client *ssh.Client) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		if _, _, err := client.SendRequest("keepalive@openssh.com", true, nil); err != nil {
			t.reset(client)
			return
		}
	}
}

// Close drops the SSH connection; open forwarded connections end with it.
func (t *Tunnel) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closed = true
	if t.client == nil {
		return nil
	}
	err := t.client.Close()
	t.client = nil
	return err
}

func dialSSH(ctx context.Context, address string, cfg *ssh.ClientConfig) (*ssh.Client, error) {
	dialer := net.Dialer{Timeout: cfg.Timeout}
	raw, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("ssh: connect to %s: %w", address, err)
	}
	_ = raw.SetDeadline(time.Now().Add(15 * time.Second)) // handshake only
	conn, channels, requests, err := ssh.NewClientConn(raw, address, cfg)
	if err != nil {
		_ = raw.Close()
		return nil, fmt.Errorf("ssh: %w", err)
	}
	_ = raw.SetDeadline(time.Time{})
	return ssh.NewClient(conn, channels, requests), nil
}

// withDeadlines gives an SSH channel the deadline support the database
// drivers rely on (the channel itself refuses SetDeadline). It relays the
// channel through an in-memory pipe, which implements deadlines.
func withDeadlines(channel net.Conn) net.Conn {
	near, far := net.Pipe()
	go func() {
		_, _ = io.Copy(channel, far)
		_ = channel.Close()
	}()
	go func() {
		_, _ = io.Copy(far, channel)
		_ = far.Close()
	}()
	return &tunnelConn{Conn: near, remote: channel.RemoteAddr()}
}

// tunnelConn reports the remote end of the channel instead of "pipe".
type tunnelConn struct {
	net.Conn
	remote net.Addr
}

func (c *tunnelConn) RemoteAddr() net.Addr { return c.remote }
