package mcpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/mcpserver"
	"github.com/datahelmsman/datahelmsman/internal/secret"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/store"
)

// served returns a pool with one folder, opened to agents for reading, behind
// a socket in dir.
func served(t *testing.T) (dir string) {
	t.Helper()
	// A short directory: socket paths are limited to about 100 bytes.
	dir, err := os.MkdirTemp("", "dhm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	db, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	box, err := secret.NewBox(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	pool := service.NewPool(nil, 10)
	t.Cleanup(func() { _ = pool.Close(context.Background()) })
	if err := pool.UseStore(db, box); err != nil {
		t.Fatal(err)
	}
	pool.AllowLocalFiles(t.TempDir())
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	user := service.Principal{ID: "u"}
	if err := pool.AddConnection(user, config.Connection{Kind: config.KindLocal, Name: "files", URI: folder}); err != nil {
		t.Fatal(err)
	}
	if err := pool.SetAgentAccess(user, pool.VisibleConnections(user)[0].ID, config.AgentRead); err != nil {
		t.Fatal(err)
	}
	stop, err := mcpserver.Listen(dir, mcpserver.New(pool.Agent(user)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	return dir
}

// An agent reaches the application through the bridge, as `datahelmsman mcp`
// does.
func TestToolsThroughTheBridge(t *testing.T) {
	dir := served(t)
	info, err := os.Stat(mcpserver.SocketPath(dir))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("socket: %v %v", info, err)
	}
	toBridge, agentOut := io.Pipe()
	agentIn, fromBridge := io.Pipe()
	go func() {
		err := mcpserver.Bridge(dir, toBridge, fromBridge)
		_ = fromBridge.CloseWithError(err)
	}()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.IOTransport{Reader: agentIn, Writer: agentOut}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()

	tools, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range tools.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	want := []string{"change", "copy", "copy_status", "create", "delete", "describe", "list", "list_sources", "read"}
	if !slices.Equal(names, want) {
		t.Errorf("tools: %v", names)
	}

	call := func(name string, arguments map[string]any) (string, bool) {
		t.Helper()
		result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: arguments})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		text, err := json.Marshal(result.Content)
		if err != nil {
			t.Fatal(err)
		}
		return string(text), result.IsError
	}
	if out, failed := call("list_sources", nil); failed || !strings.Contains(out, "files") || strings.Contains(out, "uri") {
		t.Errorf("sources: %s", out)
	}
	at := map[string]any{"source": "files", "path": []string{"a.txt"}}
	if out, failed := call("read", at); failed || !strings.Contains(out, "hello") {
		t.Errorf("read: %s", out)
	}
	if out, failed := call("delete", at); !failed || !strings.Contains(out, "only read") {
		t.Errorf("delete: %s", out)
	}
}

func TestBridgeWithoutApplication(t *testing.T) {
	err := mcpserver.Bridge(t.TempDir(), strings.NewReader(""), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "not running") {
		t.Errorf("bridge: %v", err)
	}
}
