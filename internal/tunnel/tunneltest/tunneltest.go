// Package tunneltest provides an in-process SSH server for tests: it accepts
// one password and forwards direct-tcpip channels, which is all a tunnel
// needs.
package tunneltest

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/datahelmsman/datahelmsman/internal/tunnel"
)

// Server is a running test SSH server.
type Server struct {
	// Addr is host:port; Fingerprint is the SHA256 host key fingerprint.
	Addr, Fingerprint string
	listener          net.Listener
	dials             atomic.Int64
}

// Dials reports how many forwarded connections the server opened, which
// proves that traffic really went through it.
func (s *Server) Dials() int { return int(s.dials.Load()) }

// Config returns a password configuration for the server with its host key
// pinned.
func (s *Server) Config(password string) tunnel.Config {
	host, portText, _ := net.SplitHostPort(s.Addr)
	port, _ := strconv.Atoi(portText)
	return tunnel.Config{Host: host, Port: port, User: "u", Auth: tunnel.AuthPassword, Password: password, HostKey: s.Fingerprint}
}

// Start runs the server until the test ends.
func Start(t *testing.T, password string) *Server {
	t.Helper()
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(_ ssh.ConnMetadata, got []byte) (*ssh.Permissions, error) {
		if string(got) == password {
			return nil, nil
		}
		return nil, errors.New("denied")
	}}
	cfg.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server := &Server{Addr: listener.Addr().String(), Fingerprint: tunnel.Fingerprint(signer.PublicKey()), listener: listener}
	go func() {
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			go server.serve(raw, cfg)
		}
	}()
	return server
}

func (s *Server) serve(raw net.Conn, cfg *ssh.ServerConfig) {
	conn, channels, requests, err := ssh.NewServerConn(raw, cfg)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	go func() {
		for request := range requests {
			_ = request.Reply(request.Type == "keepalive@openssh.com", nil)
		}
	}()
	for channel := range channels {
		if channel.ChannelType() == "session" {
			go serveSession(channel)
			continue
		}
		if channel.ChannelType() != "direct-tcpip" {
			_ = channel.Reject(ssh.UnknownChannelType, "only direct-tcpip")
			continue
		}
		go s.forward(channel)
	}
}

func (s *Server) forward(channel ssh.NewChannel) {
	s.dials.Add(1)
	data := channel.ExtraData()
	hostLen := binary.BigEndian.Uint32(data)
	host := string(data[4 : 4+hostLen])
	port := binary.BigEndian.Uint32(data[4+hostLen:])
	target, err := net.Dial("tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
	if err != nil {
		_ = channel.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	accepted, reqs, err := channel.Accept()
	if err != nil {
		_ = target.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	go func() { _, _ = io.Copy(target, accepted); _ = target.Close() }()
	go func() { _, _ = io.Copy(accepted, target); _ = accepted.Close() }()
}

// Echo starts a TCP server that sends back what it receives and returns its address.
func Echo(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(conn, conn); _ = conn.Close() }()
		}
	}()
	return listener.Addr().String()
}

// serveSession answers the sftp subsystem and nothing else.
func serveSession(channel ssh.NewChannel) {
	accepted, requests, err := channel.Accept()
	if err != nil {
		return
	}
	for request := range requests {
		if request.Type != "subsystem" || len(request.Payload) < 4 || string(request.Payload[4:]) != "sftp" {
			_ = request.Reply(false, nil)
			continue
		}
		_ = request.Reply(true, nil)
		server, err := sftp.NewServer(accepted)
		if err != nil {
			return
		}
		_ = server.Serve()
		_ = accepted.Close()
		return
	}
}
