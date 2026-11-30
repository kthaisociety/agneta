package db

import (
	"context"
	"strings"
	"testing"
)

// password is in every URL below; no error may show it.
const password = "s3cret"

// TestOpenHidesThePasswordInAnInvalidURL checks that a DATABASE_URL pgx can't parse is an error naming the
// setting, without the password. pgx redacts passwords only on a best-effort basis, so this pins its behaviour.
func TestOpenHidesThePasswordInAnInvalidURL(t *testing.T) {
	for name, url := range map[string]string{
		"bad sslmode":          "postgres://agneta:" + password + "@localhost:5432/agneta?sslmode=bogus",
		"unescaped slash":      "postgres://agneta:" + password + "/x@localhost:5432/agneta",
		"bad percent escape":   "postgres://agneta:" + password + "%zz@localhost:5432/agneta",
		"space in host":        "postgres://agneta:" + password + "@local host:5432/agneta",
		"keyword form":         "host=localhost password=" + password + " sslmode=bogus",
		"keyword form, quoted": "host=localhost password='" + password + "' sslmode=bogus",
	} {
		t.Run(name, func(t *testing.T) {
			pool, err := Open(context.Background(), url)
			if err == nil {
				pool.Close()
				t.Fatalf("Open accepted %q", url)
			}
			if !strings.Contains(err.Error(), "DATABASE_URL") {
				t.Errorf("error %q does not name DATABASE_URL", err)
			}
			if strings.Contains(err.Error(), password) {
				t.Errorf("error shows the password: %q", err)
			}
		})
	}
}
