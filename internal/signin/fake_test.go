package signin

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestFakePageLinksEveryPersonToTheCallback checks that the page offers each person, with a link that
// carries their code and the state it was given, escaped.
func TestFakePageLinksEveryPersonToTheCallback(t *testing.T) {
	mux := http.NewServeMux()
	Fake{}.Register(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, Fake{}.SignInURL("s&1"), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, key := range []string{"ada", "bo", "cy"} {
		want := "/auth/callback?code=fake-code-" + key + "&amp;state=s%261"
		if !strings.Contains(body, want) {
			t.Errorf("page has no link %q for %s:\n%s", want, key, body)
		}
	}
}

// TestFakeOffersTheTestPeople checks that the fake sign-in page offers the three AIS-style people.
func TestFakeOffersTheTestPeople(t *testing.T) {
	mux := http.NewServeMux()
	Fake{}.Register(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, Fake{}.SignInURL("s"), nil))
	for _, email := range []string{"test.ada@kthais.com", "test.bo@kthais.example", "test.cy@kthais.com"} {
		if !strings.Contains(rec.Body.String(), email) {
			t.Errorf("the fake sign-in page doesn't offer %s:\n%s", email, rec.Body.String())
		}
	}
}

// TestFakeFinishNamesThePerson checks that a fake code turns back into its person, and a made-up one doesn't.
func TestFakeFinishNamesThePerson(t *testing.T) {
	g, err := Fake{}.Finish(context.Background(), "fake-code-ada")
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if g.Email != "test.ada@kthais.com" || g.Subject == "" || g.RefreshToken == "" {
		t.Errorf("Finish = %+v, want ada with a subject and a refresh token", g)
	}
	for _, code := range []string{"fake-code-nobody", "ada", ""} {
		if _, err := (Fake{}).Finish(context.Background(), code); err == nil {
			t.Errorf("Finish(%q) succeeded, want an error", code)
		}
	}
}

// TestFakeRefreshRevokesCy checks that cy's refresh is refused with ErrRevoked and ada's isn't.
func TestFakeRefreshRevokesCy(t *testing.T) {
	ada, _ := Fake{}.Finish(context.Background(), "fake-code-ada")
	if _, err := (Fake{}).Refresh(context.Background(), ada.RefreshToken); err != nil {
		t.Errorf("Refresh for ada: %v, want none", err)
	}
	cy, _ := Fake{}.Finish(context.Background(), "fake-code-cy")
	if _, err := (Fake{}).Refresh(context.Background(), cy.RefreshToken); !errors.Is(err, ErrRevoked) {
		t.Errorf("Refresh for cy: %v, want ErrRevoked", err)
	}
	if _, err := (Fake{}).Refresh(context.Background(), "not-a-token"); err == nil || errors.Is(err, ErrRevoked) {
		t.Errorf("Refresh for an unknown token: %v, want an error other than ErrRevoked", err)
	}
}
