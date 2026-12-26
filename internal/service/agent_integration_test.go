//go:build integration

package service_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/service"
)

func TestIntegrationAgentKeys(t *testing.T) {
	uri := os.Getenv("DATAHELMSMAN_TEST_REDIS_URI")
	if uri == "" {
		t.Skip("DATAHELMSMAN_TEST_REDIS_URI is not set")
	}
	pool, _, _ := managed(t)
	ctx := t.Context()
	if err := pool.AddConnection(alice, config.Connection{Kind: config.KindRedis, Name: "kv", URI: uri}); err != nil {
		t.Fatal(err)
	}
	id := idOf(t, pool, alice, "kv")
	allow(t, pool, config.AgentWrite, id)
	agent := pool.Agent(alice)
	key := "agent-test:" + time.Now().Format("150405.000000000")
	hash := key + ":hash"
	t.Cleanup(func() { _, _ = pool.KVDeletePrefix(context.Background(), id, key) })
	write := service.AgentWriteRequest{Source: "kv", Path: []string{key}, Content: text("one")}
	if err := agent.Create(ctx, write); err != nil {
		t.Fatal(err)
	}
	if err := agent.Create(ctx, write); !errors.Is(err, service.ErrAlreadyExists) {
		t.Errorf("create twice: %v", err)
	}
	data, err := agent.Read(ctx, service.AgentReadRequest{Source: "kv", Path: []string{key}})
	if err != nil || *data.Content != "one" {
		t.Fatalf("read: %v %v", data, err)
	}
	write.Content, write.Revision = text("two"), data.Revision
	if err := agent.Change(ctx, write); err != nil {
		t.Fatal(err)
	}
	if err := agent.Change(ctx, write); !errors.Is(err, service.ErrConflict) {
		t.Errorf("stale revision: %v", err)
	}
	if err := pool.KVHashSet(ctx, id, hash, "f", "v"); err != nil {
		t.Fatal(err)
	}
	write.Path = []string{hash}
	if err := agent.Change(ctx, write); !errors.Is(err, service.ErrConflict) {
		t.Errorf("a hash was replaced by a string: %v", err)
	}
	if err := agent.Delete(ctx, write); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationAgentDocuments(t *testing.T) {
	uri := os.Getenv("DATAHELMSMAN_TEST_URI")
	if uri == "" {
		t.Skip("DATAHELMSMAN_TEST_URI is not set")
	}
	pool, _, _ := managed(t)
	ctx := t.Context()
	if err := pool.AddConnection(alice, config.Connection{Kind: config.KindMongo, Name: "docs", URI: uri}); err != nil {
		t.Fatal(err)
	}
	id := idOf(t, pool, alice, "docs")
	allow(t, pool, config.AgentWrite, id)
	agent := pool.Agent(alice)
	database := "dhm_agent_" + time.Now().Format("150405000000")
	t.Cleanup(func() { _ = pool.DropDatabase(context.Background(), id, database) })
	if err := pool.CreateDatabase(ctx, id, database, "c"); err != nil {
		t.Fatal(err)
	}
	write := service.AgentWriteRequest{Source: "docs", Path: []string{database, "c"}, Content: text(`{_id: 1, n: NumberLong(5)}`)}
	if err := agent.Create(ctx, write); err != nil {
		t.Fatal(err)
	}
	for _, path := range [][]string{{database}, {database, "c"}} {
		write.Path = path
		if err := agent.Delete(ctx, write); !errors.Is(err, service.ErrAgentForbidden) {
			t.Errorf("delete %v: %v", path, err)
		}
	}
	page, err := agent.Read(ctx, service.AgentReadRequest{Source: "docs", Path: write.Path, Filter: "{n: 5}"})
	if err != nil || len(page.Documents) != 1 || page.Revision != "" {
		t.Fatalf("page: %+v %v", page, err)
	}
	if _, err := agent.Read(ctx, service.AgentReadRequest{Source: "docs", Path: write.Path, Filter: `[{$out: "x"}]`}); err == nil {
		t.Error("a pipeline ran")
	}
	write.ID = page.Documents[0].ID
	one, err := agent.Read(ctx, service.AgentReadRequest{Source: "docs", Path: write.Path, ID: write.ID})
	if err != nil || one.Revision == "" {
		t.Fatalf("one: %+v %v", one, err)
	}
	write.Content, write.Revision = text(strings.Replace(one.Documents[0].Text, "5", "6", 1)), one.Revision
	if err := agent.Change(ctx, write); err != nil {
		t.Fatal(err)
	}
	if err := agent.Delete(ctx, write); err != nil {
		t.Fatal(err)
	}
}
