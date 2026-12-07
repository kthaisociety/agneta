package signin

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
)

// verifyPKCE reports whether verifier is the secret behind challenge.
//
// At the start of sign-in Claude sent challenge = base64url(sha256(verifier)), without = padding. Now, at /oauth/token, Claude sends the verifier itself. Hash it the same way and compare: only
// whoever started the sign-in knows the verifier, so a stolen code alone is useless.
func verifyPKCE(verifier, challenge string) bool {
	if verifier == "" {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(challenge)) == 1
}
