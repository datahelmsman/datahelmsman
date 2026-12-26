package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/datahelmsman/datahelmsman/internal/service"
)

// SocketPath is where the desktop application listens for agents. It lies in
// the configuration directory, which only the user can enter.
func SocketPath(dir string) string { return filepath.Join(dir, "mcp.sock") }

// Listen serves MCP on a local socket until the returned function is called.
// The caller holds the database lock of dir, so a socket left there belongs to
// no running instance.
func Listen(dir string, server *mcp.Server) (stop func(), err error) {
	path := SocketPath(dir)
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("listen for agents: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = listener.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	var sessions sync.WaitGroup
	sessions.Add(1)
	go func() {
		defer sessions.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				if !errors.Is(err, net.ErrClosed) {
					slog.Error("accept agent", "error", err)
				}
				return
			}
			sessions.Add(1)
			go func() {
				defer sessions.Done()
				// Run closes the connection when the context ends.
				if err := server.Run(ctx, &mcp.IOTransport{Reader: conn, Writer: conn}); err != nil && ctx.Err() == nil {
					slog.Debug("agent session ended", "error", err)
				}
				_ = conn.Close()
			}()
		}
	}()
	return func() {
		cancel()
		_ = listener.Close()
		sessions.Wait()
	}, nil
}

// Running reports whether an application is listening in dir.
func Running(dir string) bool {
	conn, err := net.Dial("unix", SocketPath(dir))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// Serve offers the desktop user's agents the socket. An application that cannot
// listen still works, so a failure is only logged.
func Serve(dir string, pool *service.Pool, user string) (stop func()) {
	stop, err := Listen(dir, New(pool.Agent(service.Principal{ID: user})))
	if err != nil {
		slog.Warn("agents cannot connect", "error", err)
		return func() {}
	}
	return stop
}

// Bridge connects an agent that speaks MCP on stdin and stdout to the running
// application. It opens neither the database nor any key.
func Bridge(dir string, in io.Reader, out io.Writer) error {
	conn, err := net.Dial("unix", SocketPath(dir))
	if err != nil {
		return fmt.Errorf("DataHelmsman is not running; start the desktop app first: %w", err)
	}
	defer func() { _ = conn.Close() }()
	go func() {
		_, _ = io.Copy(conn, in)
		// The agent is done; let the answers still on their way arrive.
		if unix, ok := conn.(*net.UnixConn); ok {
			_ = unix.CloseWrite()
		}
	}()
	_, err = io.Copy(out, conn)
	return err
}
