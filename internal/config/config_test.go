package config

import (
	"maps"
	"strings"
	"testing"
)

// testDatabaseURL is a placeholder: Load only checks that DATABASE_URL is set, it never connects.
const testDatabaseURL = "postgres://agneta:agneta@localhost:5432/agneta?sslmode=disable"

// env returns a getenv that answers from vars, with DATABASE_URL set unless vars sets it, and "" for anything else.
func env(vars map[string]string) func(string) string {
	return func(name string) string {
		if value, ok := vars[name]; ok {
			return value
		}
		if name == "DATABASE_URL" {
			return testDatabaseURL
		}
		return ""
	}
}

// authVars returns a fresh, complete set of sign-in settings; tests change or delete entries in it.
func authVars() map[string]string {
	return map[string]string{
		"PUBLIC_URL":             "https://agneta.example.com",
		"IDENTITY_ISSUER":        "https://identity.example.com",
		"IDENTITY_INTERNAL_URL":  "http://identity.internal:8080",
		"IDENTITY_CLIENT_ID":     "agneta",
		"IDENTITY_CLIENT_SECRET": "test-secret",
	}
}

// with returns authVars plus extra, which overrides it.
func with(extra map[string]string) map[string]string {
	vars := authVars()
	maps.Copy(vars, extra)
	return vars
}

// TestLoadReadsSettings checks that HOST, PORT and DATABASE_URL come from the environment.
func TestLoadReadsSettings(t *testing.T) {
	cfg, err := Load(env(with(map[string]string{"HOST": "127.0.0.1", "PORT": "9123"})))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Host != "127.0.0.1" || cfg.Port != 9123 || cfg.DatabaseURL != testDatabaseURL {
		t.Errorf("cfg = %+v, want host 127.0.0.1, port 9123 and the test database URL", cfg)
	}
}

// TestLoadRequiresDatabaseURL checks that an unset or blank DATABASE_URL is an error naming the setting.
func TestLoadRequiresDatabaseURL(t *testing.T) {
	for _, value := range []string{"", "  "} {
		t.Run(value, func(t *testing.T) {
			_, err := Load(env(map[string]string{"DATABASE_URL": value}))
			if err == nil {
				t.Fatalf("Load accepted DATABASE_URL=%q", value)
			}
			if !strings.Contains(err.Error(), "DATABASE_URL") {
				t.Errorf("error %q does not name DATABASE_URL", err)
			}
		})
	}
}

// TestLoadDefaultsPort checks that an unset PORT gives port 8000.
func TestLoadDefaultsPort(t *testing.T) {
	cfg, err := Load(env(authVars()))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Port != 8000 {
		t.Errorf("Port = %d, want 8000", cfg.Port)
	}
}

// TestLoadRejectsInvalidPort checks that a bad PORT is an error naming the setting.
func TestLoadRejectsInvalidPort(t *testing.T) {
	for _, value := range []string{"abc", "80a", "0", "-1", "65536", " "} {
		t.Run(value, func(t *testing.T) {
			_, err := Load(env(with(map[string]string{"PORT": value})))
			if err == nil {
				t.Fatalf("Load accepted PORT=%q", value)
			}
			if !strings.Contains(err.Error(), "PORT") {
				t.Errorf("error %q does not name PORT", err)
			}
		})
	}
}

// TestLoadReadsAuthSettings checks that every sign-in setting lands in its field.
func TestLoadReadsAuthSettings(t *testing.T) {
	cfg, err := Load(env(authVars()))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := Config{
		Port:                 8000,
		PublicURL:            "https://agneta.example.com",
		IdentityIssuer:       "https://identity.example.com",
		IdentityInternalURL:  "http://identity.internal:8080",
		IdentityClientID:     "agneta",
		IdentityClientSecret: "test-secret",
		AllowedEmailDomain:   "kthais.com",
		DatabaseURL:          testDatabaseURL,
	}
	if cfg != want {
		t.Errorf("cfg =\n %+v\nwant\n %+v", cfg, want)
	}
}

// TestLoadRequiresAuthSettings checks that each missing or blank sign-in setting is an error naming it.
func TestLoadRequiresAuthSettings(t *testing.T) {
	for name := range authVars() {
		for _, value := range []string{"", "   "} {
			t.Run(name+"="+value, func(t *testing.T) {
				_, err := Load(env(with(map[string]string{name: value})))
				if err == nil {
					t.Fatalf("Load accepted %s=%q", name, value)
				}
				if !strings.Contains(err.Error(), name) {
					t.Errorf("error %q does not name %s", err, name)
				}
			})
		}
	}
}

// TestLoadAuthDisabled checks that AUTH_DISABLED=true needs no sign-in settings.
func TestLoadAuthDisabled(t *testing.T) {
	cfg, err := Load(env(map[string]string{"AUTH_DISABLED": "true"}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.AuthDisabled {
		t.Error("AuthDisabled = false, want true")
	}
}

// TestLoadRejectsInvalidAuthDisabled checks that a value other than true/false is an error naming it.
func TestLoadRejectsInvalidAuthDisabled(t *testing.T) {
	for _, value := range []string{"yes", "on", "tru"} {
		t.Run(value, func(t *testing.T) {
			_, err := Load(env(with(map[string]string{"AUTH_DISABLED": value})))
			if err == nil {
				t.Fatalf("Load accepted AUTH_DISABLED=%q", value)
			}
			if !strings.Contains(err.Error(), "AUTH_DISABLED") {
				t.Errorf("error %q does not name AUTH_DISABLED", err)
			}
		})
	}
}

// TestLoadReadsEmailDomain checks that AUTH_ALLOWED_EMAIL_DOMAIN is trimmed and lowercased.
func TestLoadReadsEmailDomain(t *testing.T) {
	cfg, err := Load(env(with(map[string]string{"AUTH_ALLOWED_EMAIL_DOMAIN": " Example.COM "})))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.AllowedEmailDomain != "example.com" {
		t.Errorf("AllowedEmailDomain = %q, want example.com", cfg.AllowedEmailDomain)
	}
}

// TestLoadIdentityFakeNeedsOnlyPublicURL checks that the fake doesn't need identity-service's settings,
// but still needs PUBLIC_URL.
func TestLoadIdentityFakeNeedsOnlyPublicURL(t *testing.T) {
	cfg, err := Load(env(map[string]string{"IDENTITY_FAKE": "true", "PUBLIC_URL": "https://agneta.example.com"}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.IdentityFake || cfg.PublicURL != "https://agneta.example.com" {
		t.Errorf("cfg = %+v, want IdentityFake and PUBLIC_URL set", cfg)
	}
	if _, err := Load(env(map[string]string{"IDENTITY_FAKE": "true"})); err == nil || !strings.Contains(err.Error(), "PUBLIC_URL") {
		t.Errorf("Load without PUBLIC_URL: err = %v, want one naming PUBLIC_URL", err)
	}
}

// TestLoadRejectsInvalidIdentityFake checks that IDENTITY_FAKE must be true or false.
func TestLoadRejectsInvalidIdentityFake(t *testing.T) {
	_, err := Load(env(with(map[string]string{"IDENTITY_FAKE": "yes"})))
	if err == nil || !strings.Contains(err.Error(), "IDENTITY_FAKE") {
		t.Errorf("err = %v, want one naming IDENTITY_FAKE", err)
	}
}
