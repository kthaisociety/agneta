// Package config reads every setting from the environment, once, at startup (docs/pcr/0005).
package config

import (
	"fmt"
	"strconv"
	"strings"
)

// defaultPort matches the port the container image exposes.
const defaultPort = 8000

// Config holds the settings the service reads from its environment.
type Config struct {
	// Host is the bind address; empty binds all interfaces, as the container needs.
	Host string
	// Port is the TCP port the service listens on.
	Port int
	// DatabaseURL is the Postgres connection string. It has no default: Load fails when it is unset or blank.
	DatabaseURL string
}

// Load reads the settings through getenv; an invalid PORT or a missing DATABASE_URL is an error naming it.
func Load(getenv func(string) string) (Config, error) {
	port, err := loadPort(getenv("PORT"))
	if err != nil {
		return Config{}, err
	}
	databaseURL, err := loadDatabaseURL(getenv("DATABASE_URL"))
	if err != nil {
		return Config{}, err
	}
	return Config{Host: strings.TrimSpace(getenv("HOST")), Port: port, DatabaseURL: databaseURL}, nil
}

// loadDatabaseURL gives raw without surrounding spaces, or an error if nothing is left.
func loadDatabaseURL(raw string) (string, error) {
	databaseURL := strings.TrimSpace(raw)
	if databaseURL == "" {
		return "", fmt.Errorf("DATABASE_URL is not set")
	}
	return databaseURL, nil
}

// loadPort parses raw as a port from 1 to 65535, or gives the default for "".
func loadPort(raw string) (int, error) {
	if raw == "" {
		return defaultPort, nil
	}
	port, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("PORT %q is not a number", raw)
	}
	if port < 1 || port > 65535 {
		return 0, fmt.Errorf("PORT %d is out of range 1-65535", port)
	}
	return port, nil
}
