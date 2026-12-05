package e2e

import (
	"strings"
	"testing"
)

func TestRegisterReturnsUserAndToken(t *testing.T) {
	base := baseURL(t)
	email := "  Mixed.Case-" + uniqEmail() + "  "
	r := do(t, "POST", base+"/api/auth/register", "", map[string]string{"email": email, "password": password, "name": "Ada"})
	if r.Status != 201 {
		t.Fatalf("register: %d %s", r.Status, r.Body)
	}
	m := r.json(t)
	u := m["user"].(map[string]any)
	if len(u) != 4 || u["email"] != strings.TrimSpace(email) || u["name"] != "Ada" {
		t.Fatalf("user %v", u)
	}
	if id, _ := u["id"].(string); id == "" {
		t.Fatal("no id")
	}
	tok, _ := m["token"].(string)
	if len(tok) < 32 {
		t.Fatalf("token %q", tok)
	}
	low := strings.ToLower(string(r.Body))
	if strings.Contains(low, "hash") || strings.Contains(low, "password") || strings.Contains(string(r.Body), password) {
		t.Fatalf("secret leaked: %s", r.Body)
	}
	me := do(t, "GET", base+"/api/me", tok, nil)
	if me.Status != 200 || me.json(t)["user"].(map[string]any)["id"] != u["id"] {
		t.Fatalf("me: %d %s", me.Status, me.Body)
	}
}

func TestRegisterDuplicateEmailIs409CaseInsensitive(t *testing.T) {
	base := baseURL(t)
	email := uniqEmail()
	register(t, base, email)
	for _, e := range []string{email, strings.ToUpper(email), " " + email + " "} {
		r := do(t, "POST", base+"/api/auth/register", "", map[string]string{"email": e, "password": password, "name": "B"})
		expectErr(t, r, 409, "email_taken")
	}
}

func TestRegisterValidation(t *testing.T) {
	base := baseURL(t)
	reg := func(email, pw, name string) resp {
		return do(t, "POST", base+"/api/auth/register", "", map[string]string{"email": email, "password": pw, "name": name})
	}
	for _, tc := range []struct {
		name, email, pw, uname string
		want                   int
	}{
		{"9 chars", uniqEmail(), strings.Repeat("x", 9), "n", 400},
		{"10 chars", uniqEmail(), strings.Repeat("x", 10), "n", 201},
		{"1024 chars", uniqEmail(), strings.Repeat("x", 1024), "n", 201},
		{"1025 chars", uniqEmail(), strings.Repeat("x", 1025), "n", 400},
		{"10 two-byte chars", uniqEmail(), strings.Repeat("é", 10), "n", 201},
		{"9 two-byte chars", uniqEmail(), strings.Repeat("é", 9), "n", 400},
		{"1024 two-byte chars", uniqEmail(), strings.Repeat("é", 1024), "n", 201},
		{"bad email", "not-an-email", password, "n", 400},
		{"empty email", "", password, "n", 400},
		{"no name", uniqEmail(), password, "", 400},
		{"blank name", uniqEmail(), password, "   ", 400},
		{"long name", uniqEmail(), password, strings.Repeat("n", 201), 400},
		{"long email", strings.Repeat("a", 250) + "@example.com", password, "n", 400},
	} {
		r := reg(tc.email, tc.pw, tc.uname)
		if r.Status != tc.want {
			t.Errorf("%s: got %d %s, want %d", tc.name, r.Status, r.Body, tc.want)
		} else if tc.want == 400 && r.errCode(t) != "validation_error" {
			t.Errorf("%s: code %s", tc.name, r.Body)
		}
	}
	for _, body := range []string{`{}`, `{"email":"` + uniqEmail() + `","name":"n"}`, `{"email":"` + uniqEmail() + `","password":"0123456789"}`} {
		expectErr(t, do(t, "POST", base+"/api/auth/register", "", body), 400, "validation_error")
	}
}

func TestLoginOKCaseInsensitiveAndLongPasswordNotTruncated(t *testing.T) {
	base := baseURL(t)
	email := uniqEmail()
	long := strings.Repeat("a", 100) + "X"
	r := do(t, "POST", base+"/api/auth/register", "", map[string]string{"email": email, "password": long, "name": "L"})
	if r.Status != 201 {
		t.Fatalf("register %d", r.Status)
	}
	expectErr(t, login(t, base, email, strings.Repeat("a", 100)+"Y"), 401, "unauthenticated")
	ok := login(t, base, strings.ToUpper(email), long)
	if ok.Status != 200 {
		t.Fatalf("login: %d %s", ok.Status, ok.Body)
	}
	m := ok.json(t)
	if m["user"].(map[string]any)["email"] != email {
		t.Fatalf("user %v", m["user"])
	}
	if do(t, "GET", base+"/api/me", m["token"].(string), nil).Status != 200 {
		t.Fatal("login token rejected")
	}
}

func TestLoginFailureSameForUnknownAndWrong(t *testing.T) {
	base := baseURL(t)
	email := uniqEmail()
	register(t, base, email)
	wrong := login(t, base, email, "wrong-password-1")
	unknown := login(t, base, uniqEmail(), "wrong-password-1")
	expectErr(t, wrong, 401, "unauthenticated")
	expectErr(t, unknown, 401, "unauthenticated")
	if string(wrong.Body) != string(unknown.Body) {
		t.Fatalf("bodies differ: %s vs %s", wrong.Body, unknown.Body)
	}
}

func TestLoginValidation(t *testing.T) {
	base := baseURL(t)
	expectErr(t, do(t, "POST", base+"/api/auth/login", "", `{}`), 400, "validation_error")
	expectErr(t, do(t, "POST", base+"/api/auth/login", "", `{"email":"a@b.co"}`), 400, "validation_error")
}

func TestLoginRateLimit(t *testing.T) {
	base := baseURL(t)
	email := uniqEmail()
	register(t, base, email)
	for i := 0; i < 10; i++ {
		expectErr(t, login(t, base, email, "wrong-password-1"), 401, "unauthenticated")
	}
	// the 11th attempt inside 60 s is refused, even with the right password, and the
	// email's case doesn't matter
	expectErr(t, login(t, base, email, "wrong-password-1"), 429, "rate_limited")
	expectErr(t, login(t, base, email, password), 429, "rate_limited")
	expectErr(t, login(t, base, strings.ToUpper(email), password), 429, "rate_limited")
	// another email is not affected
	other := uniqEmail()
	register(t, base, other)
	if r := login(t, base, other, password); r.Status != 200 {
		t.Fatalf("other email: %d %s", r.Status, r.Body)
	}
}

// D5: "more than 10" failures. Exactly 10 failures do not lock the account; the 11th does.
func failLogins(t *testing.T, base, email string, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		expectErr(t, login(t, base, email, "wrong-password-1"), 401, "unauthenticated")
	}
}

func TestLoginTenFailuresThenRightPasswordSucceeds(t *testing.T) {
	base := baseURL(t)
	email := uniqEmail()
	register(t, base, email)
	failLogins(t, base, email, 10)
	if r := login(t, base, email, password); r.Status != 200 {
		t.Fatalf("right password after 10 failures: %d %s", r.Status, r.Body)
	}
}

func TestLoginEleventhFailureIs429(t *testing.T) {
	base := baseURL(t)
	email := uniqEmail()
	register(t, base, email)
	failLogins(t, base, email, 10)
	expectErr(t, login(t, base, email, "wrong-password-1"), 429, "rate_limited")
}

func TestLoginElevenFailuresThenRightPasswordIs429(t *testing.T) {
	base := baseURL(t)
	email := uniqEmail()
	register(t, base, email)
	failLogins(t, base, email, 10)
	expectErr(t, login(t, base, email, "wrong-password-1"), 429, "rate_limited")
	expectErr(t, login(t, base, email, password), 429, "rate_limited")
}

func TestLoginRateLimitAppliesToUnknownEmails(t *testing.T) {
	base := baseURL(t)
	email := uniqEmail()
	for i := 0; i < 10; i++ {
		expectErr(t, login(t, base, email, "wrong-password-1"), 401, "unauthenticated")
	}
	expectErr(t, login(t, base, email, "wrong-password-1"), 429, "rate_limited")
}

func TestLogoutKillsOnlyThatToken(t *testing.T) {
	base := baseURL(t)
	email := uniqEmail()
	_, t1 := register(t, base, email)
	r := login(t, base, email, password)
	t2 := r.json(t)["token"].(string)
	if t1 == t2 {
		t.Fatal("same token twice")
	}
	if r := do(t, "POST", base+"/api/auth/logout", t1, nil); r.Status != 204 || len(r.Body) != 0 {
		t.Fatalf("logout: %d %s", r.Status, r.Body)
	}
	expectErr(t, do(t, "GET", base+"/api/me", t1, nil), 401, "unauthenticated")
	expectErr(t, do(t, "POST", base+"/api/auth/logout", t1, nil), 401, "unauthenticated")
	if r := do(t, "GET", base+"/api/me", t2, nil); r.Status != 200 {
		t.Fatalf("other token: %d", r.Status)
	}
}

func TestAuthRequired(t *testing.T) {
	base := baseURL(t)
	expectErr(t, do(t, "GET", base+"/api/me", "", nil), 401, "unauthenticated")
	expectErr(t, do(t, "GET", base+"/api/me", "not-a-token", nil), 401, "unauthenticated")
	expectErr(t, do(t, "POST", base+"/api/auth/logout", "", nil), 401, "unauthenticated")
	for _, h := range []string{"Basic abc", "Bearer", "Bearer ", "bearer", strings.Repeat("x", 600)} {
		r := doHeader(t, base+"/api/me", h)
		expectErr(t, r, 401, "unauthenticated")
	}
}
