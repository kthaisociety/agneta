package signin

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strings"
)

// Fake stands in for identity-service (IT-125) until the real one is ready: a page where you pick a
// synthetic person instead of signing in with Google. Local work, demos and staging, never production
// (IDENTITY_FAKE=true, docs/adr/0004). Anyone who reaches the page can sign in, so only synthetic data belongs
// behind it.
//
// It keeps no state: the codes and refresh tokens it hands out just name the person picked.
type Fake struct{}

// Fake must have every Identity method; this line stops the build if one is missing or has the wrong shape.
var _ Identity = Fake{}

// fakePerson is one synthetic person on the fake sign-in page. No real names here (AGENTS.md).
type fakePerson struct {
	Key, Email, Note string
}

// fakePeople covers the three cases IT-125 needs to demo, with the default AUTH_ALLOWED_EMAIL_DOMAIN=kthais.com:
//   - ada, test.ada@kthais.com: signs in normally
//   - bo, test.bo@kthais.example: outside the allowed domain, refused with the reconnect page
//   - cy, test.cy@kthais.com: signs in, then is revoked at the next refresh
//
// Synthetic people are test.-prefixed kthais.com addresses, plus kthais.example for the refused one (ADR 0004).
var fakePeople = []fakePerson{
	{"ada", "test.ada@kthais.com", "signs in normally"},
	{"bo", "test.bo@kthais.example", "outside the allowed domain: gets the reconnect page"},
	{"cy", "test.cy@kthais.com", "signs in, but access is revoked at the next refresh"},
}

// The prefixes on what the fake hands out, so Finish and Refresh can tell which person it was.
const (
	fakeCodePrefix    = "fake-code-"
	fakeRefreshPrefix = "fake-refresh-"
)

// errFakeUnknown is returned for a code or refresh token the fake never handed out.
var errFakeUnknown = errors.New("fake identity: unknown code or token")

// SignInURL sends the browser to the fake sign-in page on agneta itself.
func (Fake) SignInURL(state string) string {
	return "/fake-identity/sign-in?" + url.Values{"state": {state}}.Encode()
}

// Finish turns a fake code back into the person it names.
func (Fake) Finish(_ context.Context, code string) (Grant, error) {
	p, ok := fakeLookup(code, fakeCodePrefix)
	if !ok {
		return Grant{}, errFakeUnknown
	}
	return Grant{Subject: "fake-" + p.Key, Email: p.Email, RefreshToken: fakeRefreshPrefix + p.Key}, nil
}

// Refresh refuses cy with ErrRevoked, and lets everyone else keep their refresh token.
func (Fake) Refresh(_ context.Context, refreshToken string) (string, error) {
	p, ok := fakeLookup(refreshToken, fakeRefreshPrefix)
	if !ok {
		return "", errFakeUnknown
	}
	if p.Key == "cy" {
		return "", ErrRevoked
	}
	return refreshToken, nil
}

// fakeLookup finds the person named by value after prefix, e.g. "fake-code-ada" → ada.
func fakeLookup(value, prefix string) (fakePerson, bool) {
	key, ok := strings.CutPrefix(value, prefix)
	if !ok {
		return fakePerson{}, false
	}
	for _, p := range fakePeople {
		if p.Key == key {
			return p, true
		}
	}
	return fakePerson{}, false
}

// Register adds the fake sign-in page to mux.
func (f Fake) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /fake-identity/sign-in", f.serveSignIn)
}

// fakePage lists the people; each link goes to /auth/callback the way identity-service would redirect.
// html/template escapes every value it inserts, so the state can't break out of the page.
var fakePage = template.Must(template.New("fake").Parse(`<!doctype html>
<meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Fake sign-in</title>
<h1>Fake identity-service</h1>
<p>A stand-in for identity-service, for local work, demos and staging, never production. Use synthetic interviews only. Pick who you are:</p>
<ul>{{range .People}}
<li><a href="{{.Link}}">{{.Email}}</a>: {{.Note}}</li>{{end}}
</ul>`))

// serveSignIn shows the fake sign-in page for the state agneta passed along.
func (Fake) serveSignIn(w http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	type row struct {
		fakePerson
		Link string
	}
	var rows []row
	for _, p := range fakePeople {
		link := "/auth/callback?" + url.Values{"code": {fakeCodePrefix + p.Key}, "state": {state}}.Encode()
		rows = append(rows, row{p, link})
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fakePage.Execute(w, struct{ People []row }{rows})
}
