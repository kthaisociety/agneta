package signin

import "testing"

// TestAllowedEmail checks which addresses count as the allowed domain, including the lookalike traps.
func TestAllowedEmail(t *testing.T) {
	tests := []struct {
		email string
		want  bool
	}{
		{"ada@kthais.com", true},
		{"ADA@KTHAIS.COM", true},
		{"Ada@Kthais.com", true},
		{"ada@gmail.com", false},
		{"ada@evilkthais.com", false},      // ends with "kthais.com", but it's a different domain
		{"ada@kthais.com.evil.com", false}, // starts with it, still a different domain
		{"ada@sub.kthais.com", false},      // a subdomain is not the domain
		{"a@b@kthais.com", false},          // an address has exactly one @
		{"kthais.com", false},              // no @ at all
		{"@kthais.com", false},             // nothing before the @
		{"", false},
	}
	for _, tt := range tests {
		t.Run(tt.email, func(t *testing.T) {
			if got := allowedEmail(tt.email, "kthais.com"); got != tt.want {
				t.Errorf("allowedEmail(%q, \"kthais.com\") = %v, want %v", tt.email, got, tt.want)
			}
		})
	}
}
