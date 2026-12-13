package config

import "testing"

func TestValidate(t *testing.T) {
	base := Config{Auth: AuthNone, BaseURL: "/", HealthPath: "/status"}
	tests := []struct {
		name    string
		mutate  func(*Config)
		wantErr bool
		baseURL string
	}{
		{"open", func(*Config) {}, false, "/"},
		{"form with credentials", func(c *Config) { c.Auth, c.Username, c.Password = AuthForm, "u", "p" }, false, "/"},
		{"basic without password", func(c *Config) { c.Auth, c.Username = AuthBasic, "u" }, true, ""},
		{"unknown strategy", func(c *Config) { c.Auth = "oidc" }, true, ""},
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
