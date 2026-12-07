package signin

import (
	"context"
	"errors"
)

// Identity is the only place agneta talks to identity-service (IS), the service that knows who someone is.
// The rest of the sign-in code calls these three methods and nothing else, so the fake (IDENTITY_FAKE=true)
// and, later, the real IS client can be swapped without changing anything else.
type Identity interface {
	// SignInURL is where to send the Advisor's browser to sign in. IS sends the browser back to
	// /auth/callback with a code and the same state.
	SignInURL(state string) string
	// Finish trades the code from /auth/callback for who signed in: the returned Grant has the person's IS
	// user ID, email and IS refresh token.
	Finish(ctx context.Context, code string) (Grant, error)
	// Refresh asks IS whether the person may still sign in, and returns a new IS refresh token.
	// ErrRevoked means no: the person was removed and their grant must end.
	Refresh(ctx context.Context, refreshToken string) (string, error)
}

// ErrRevoked is what Identity.Refresh returns when IS refuses: the person's access has ended.
var ErrRevoked = errors.New("identity-service refused the refresh: access revoked")
