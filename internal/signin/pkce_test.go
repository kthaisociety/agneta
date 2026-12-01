package signin

import "testing"

// A verifier and its S256 challenge, computed outside Go:
// python3 -c "import hashlib,base64; print(base64.urlsafe_b64encode(hashlib.sha256(V.encode()).digest()).rstrip(b'=').decode())"
const (
	testVerifier  = "dBjftJeZ4CVP-mJ92K9qPxjYgoxgRvWYoorupNkO2Ch3T8qDfHCOAdUbkrxeghwaE"
	testChallenge = "Kj4KCgWKOeyNvSeBo9QXo8QXL81uuk3P4nWI9KhB1O4"
)

// TestVerifyPKCE checks the right verifier, and every way a wrong one must fail.
func TestVerifyPKCE(t *testing.T) {
	tests := []struct {
		name                string
		verifier, challenge string
		want                bool
	}{
		{"right verifier", testVerifier, testChallenge, true},
		{"wrong verifier", testVerifier + "x", testChallenge, false},
		{"the challenge itself sent as verifier", testChallenge, testChallenge, false},
		{"empty verifier", "", testChallenge, false},
		{"challenge with = padding", testVerifier, testChallenge + "=", false},
		{"empty both", "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := verifyPKCE(tt.verifier, tt.challenge); got != tt.want {
				t.Errorf("verifyPKCE(%q, %q) = %v, want %v", tt.verifier, tt.challenge, got, tt.want)
			}
		})
	}
}
