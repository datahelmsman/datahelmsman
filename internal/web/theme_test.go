package web_test

import (
	"strings"
	"testing"

	"github.com/datahelmsman/datahelmsman/internal/web"
)

func TestPagesLoadTheThemeScriptBeforeTheStylesheet(t *testing.T) {
	c := newClient(t, sqlBackend(), web.Options{})
	_, body := c.get("/")
	script, sheet := strings.Index(body, "static/theme.js"), strings.Index(body, "static/app.css")
	if script < 0 || sheet < 0 || script > sheet {
		t.Errorf("theme.js must load before app.css: %d %d", script, sheet)
	}
	if !strings.Contains(body, "data-theme-toggle") {
		t.Errorf("no theme switch in the navigation bar")
	}
}
