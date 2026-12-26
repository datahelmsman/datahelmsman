package web_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/datahelmsman/datahelmsman/internal/bootstrap"
	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/mcpserver"
	"github.com/datahelmsman/datahelmsman/internal/service"
	"github.com/datahelmsman/datahelmsman/internal/web"
)

type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// A server admits agents over HTTP with a user's token, and nothing else.
func TestAgentsOverHTTP(t *testing.T) {
	app, err := bootstrap.Open(config.Config{Dir: t.TempDir(), AllowRegistration: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close(context.Background()) })
	admin, err := app.Accounts.Register("admin@example.org", "a long enough password")
	if err != nil {
		t.Fatal(err)
	}
	principal := service.Principal{ID: admin.ID, Admin: true}
	if err := app.Pool.AddConnection(principal, config.Connection{Name: "docs", URI: "mongodb://secret:pw@127.0.0.1:1", Agent: config.AgentRead}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(web.New(app.Pool, web.Options{
		Accounts: app.Accounts, BaseURL: "/dhm/", MaxBodyBytes: 1 << 20, Agents: mcpserver.HTTP(app.Pool),
	}))
	t.Cleanup(server.Close)
	endpoint := server.URL + "/dhm/mcp"

	connect := func(token string) (*mcp.ClientSession, error) {
		client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		return client.Connect(t.Context(), &mcp.StreamableClientTransport{
			Endpoint: endpoint, HTTPClient: &http.Client{Transport: bearer(token)}, DisableStandaloneSSE: true, MaxRetries: -1,
		}, nil)
	}
	refused := func(what, token string) {
		t.Helper()
		if session, err := connect(token); err == nil {
			_ = session.Close()
			t.Errorf("%s was admitted", what)
		}
	}
	refused("no token", "")
	refused("a made-up token", "dhm_nothing")
	if _, err := app.Accounts.NewAgentToken(admin.ID, "wrong password"); err == nil {
		t.Fatal("a token without the password")
	}
	token, err := app.Accounts.NewAgentToken(admin.ID, "a long enough password")
	if err != nil {
		t.Fatal(err)
	}
	session, err := connect(token)
	if err != nil {
		t.Fatal(err)
	}
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "list_sources"})
	if err != nil {
		t.Fatal(err)
	}
	text := result.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, `"docs"`) || strings.Contains(text, "secret") {
		t.Errorf("sources: %s", text)
	}
	_ = session.Close()

	replaced, err := app.Accounts.NewAgentToken(admin.ID, "a long enough password")
	if err != nil {
		t.Fatal(err)
	}
	refused("the replaced token", token)
	if err := app.Accounts.RevokeAgentToken(admin.ID); err != nil {
		t.Fatal(err)
	}
	refused("the revoked token", replaced)

	// A browser session is no way in.
	response, err := http.Post(endpoint, "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if body, _ := io.ReadAll(response.Body); response.StatusCode != http.StatusUnauthorized || !regexp.MustCompile(`token`).Match(body) {
		t.Errorf("without a token: %d %s", response.StatusCode, body)
	}
}

// The account page creates and revokes the token.
func TestAccountPageManagesTheAgentToken(t *testing.T) {
	opts, accountsService := accounts(t)
	opts.Agents = func(string) http.Handler { return http.NotFoundHandler() }
	c := newClient(t, fakeBackend{}, opts)
	expectStatus(t, c.register(adminEmail, goodPass), http.StatusFound)
	_, page := c.get("/account")
	if !strings.Contains(page, "You have no token.") {
		t.Fatalf("account page: %s", page)
	}
	form := url.Values{"current": {goodPass}, "_csrf": {csrfFrom(t, page)}}
	response, shown := c.do(http.MethodPost, "/account/agent-token", nil, form)
	expectStatus(t, response, http.StatusOK)
	token := regexp.MustCompile(`dhm_[A-Za-z0-9_-]{43}`).FindString(shown)
	if _, err := accountsService.AgentUser(token); err != nil {
		t.Fatalf("shown token %q: %v", token, err)
	}
	if _, page = c.get("/account"); strings.Contains(page, token) || !strings.Contains(page, "Revoke token") {
		t.Error("the account page after creating")
	}
	response, _ = c.do(http.MethodPost, "/account/agent-token/revoke", nil, form)
	expectStatus(t, response, http.StatusFound)
	if _, err := accountsService.AgentUser(token); err == nil {
		t.Error("the revoked token still admits")
	}
}
