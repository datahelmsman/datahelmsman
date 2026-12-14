package web_test

import (
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/web"
)

func TestSQLSearchListsHitsAsTableLinks(t *testing.T) {
	c := newClient(t, sqlBackend(), web.Options{})
	response, body := c.get("/c/lite/search?q=name")
	if response.StatusCode != 200 || !strings.Contains(body, "/c/lite/sql/main/users") || !strings.Contains(body, "users.name") {
		t.Errorf("search: %d %s", response.StatusCode, body)
	}
	_, body = c.get("/c/lite/search?q=%3Cscript%3E")
	if strings.Contains(body, "<script>") {
		t.Errorf("query not escaped: %s", body)
	}
	response, _ = c.get("/c/lite/search?q=" + strings.Repeat("a", 101))
	if response.StatusCode != 400 {
		t.Errorf("long query: %d", response.StatusCode)
	}
}
