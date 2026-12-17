package config

import "testing"

func TestValidate(t *testing.T) {
	base := Config{BaseURL: "/", HealthPath: "/status"}
	tests := []struct {
		name    string
		mutate  func(*Config)
		wantErr bool
		baseURL string
	}{
		{"open", func(*Config) {}, false, "/"},
		{"base url normalised", func(c *Config) { c.BaseURL = "mongo" }, false, "/mongo/"},
		{"health path without slash", func(c *Config) { c.HealthPath = "status" }, true, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := base
			test.mutate(&cfg)
			err := cfg.Validate()
			if (err != nil) != test.wantErr {
				t.Fatalf("Validate() = %v, wantErr %v", err, test.wantErr)
			}
			if err == nil && cfg.BaseURL != test.baseURL {
				t.Fatalf("BaseURL = %q, want %q", cfg.BaseURL, test.baseURL)
			}
		})
	}
}

func TestHealthPathMustBeAPlainPath(t *testing.T) {
	for path, ok := range map[string]bool{"/status": true, "/health/z": true, "/{x}": false, "/*": false, "status": false, "/login": false, "/c/x": false, "/": false} {
		c := Config{BaseURL: "/", HealthPath: path}
		if err := c.Validate(); (err == nil) != ok {
			t.Errorf("%q: err = %v, want ok=%v", path, err, ok)
		}
	}
}
