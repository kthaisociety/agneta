package config

import (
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

// TestLoadReadsSettings checks that HOST, PORT and DATABASE_URL come from the environment.
func TestLoadReadsSettings(t *testing.T) {
	cfg, err := Load(env(map[string]string{"HOST": "127.0.0.1", "PORT": "9123"}))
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
	cfg, err := Load(env(nil))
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
			_, err := Load(env(map[string]string{"PORT": value}))
			if err == nil {
				t.Fatalf("Load accepted PORT=%q", value)
			}
			if !strings.Contains(err.Error(), "PORT") {
				t.Errorf("error %q does not name PORT", err)
			}
		})
	}
}
