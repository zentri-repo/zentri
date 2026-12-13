// SPDX-License-Identifier: Apache-2.0

//go:build integration

package api_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"zentri.dev/zentri/server/internal/auth"
	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/testdb"
)

const connectHost = "example.com" // httptest's default Host

var formField = regexp.MustCompile(`name="form" value="([0-9a-f]{64})"`)

// browser is a person's browser: one cookie, and forms posted from the page.
type browser struct {
	t      *testing.T
	w      *testdb.World
	cookie string
	origin string
}

func newBrowser(t *testing.T, w *testdb.World) *browser {
	return &browser{t: t, w: w, origin: "https://" + connectHost}
}

func (b *browser) header() http.Header {
	h := http.Header{}
	if b.cookie != "" {
		h.Set("Cookie", "__Host-zentri="+b.cookie)
	}
	return h
}

func (b *browser) get(path string) testdb.Response {
	b.t.Helper()
	return b.w.DoHeader(b.t, "GET", path, "", b.header(), nil)
}

func (b *browser) post(path string, form url.Values) testdb.Response {
	b.t.Helper()
	h := b.header()
	h.Set("Content-Type", "application/x-www-form-urlencoded")
	if b.origin != "" {
		h.Set("Origin", b.origin)
	}
	r := b.w.DoHeader(b.t, "POST", path, "", h, form.Encode())
	for _, c := range (&http.Response{Header: r.Header}).Cookies() {
		if c.MaxAge < 0 {
			b.cookie = ""
		} else {
			b.cookie = c.Value
		}
	}
	return r
}

// signIn signs the browser in as handle with a fresh invite code.
func (b *browser) signIn(c testdb.Caller) {
	b.t.Helper()
	inv, err := b.w.Auth.CreateInvite(testdb.Ctx(b.t), b.w.Admin.P, c.P.UserID)
	if err != nil {
		b.t.Fatal(err)
	}
	if r := b.post("/connect/sign-in", url.Values{"invite": {inv.Code}}); r.Status != http.StatusSeeOther || b.cookie == "" {
		b.t.Fatalf("sign in: %d %s", r.Status, r.Body)
	}
}

// decide presses a button on the page for code.
func (b *browser) decide(code, decision string) testdb.Response {
	b.t.Helper()
	return b.post("/connect/decide", url.Values{"code": {code}, "decision": {decision}, "form": {b.form()}})
}

func (b *browser) form() string {
	b.t.Helper()
	m := formField.FindSubmatch(b.get("/connect").Body)
	if m == nil {
		b.t.Fatal("the page carries no form token")
	}
	return string(m[1])
}

type started struct {
	DeviceCode string `json:"device_code"`
	UserCode   string `json:"user_code"`
	Path       string `json:"path"`
	ExpiresIn  int    `json:"expires_in"`
	Interval   int    `json:"interval"`
}

func startJoin(t *testing.T, w *testdb.World, project, computer string) started {
	t.Helper()
	r := w.Do(t, "POST", "/v1/join", "", map[string]any{"project": project, "computer": computer, "system": "macOS"})
	if r.Status != http.StatusCreated {
		t.Fatalf("start: %d %s", r.Status, r.Body)
	}
	var s started
	r.JSON(t, &s)
	return s
}

type polled struct {
	Status   string `json:"status"`
	Interval int    `json:"interval"`
	Redeemed *struct {
		Token string `json:"token"`
		User  struct {
			Handle string `json:"handle"`
		} `json:"user"`
	} `json:"redeemed"`
}

func poll(t *testing.T, w *testdb.World, device string) polled {
	t.Helper()
	r := w.Do(t, "POST", "/v1/join/poll", "", map[string]any{"device_code": device})
	if r.Status != http.StatusOK {
		t.Fatalf("poll: %d %s", r.Status, r.Body)
	}
	var p polled
	r.JSON(t, &p)
	return p
}

func audits(t *testing.T, w *testdb.World, action string) int {
	t.Helper()
	var n int
	if err := w.Owner.QueryRow(testdb.Ctx(t), `SELECT count(*) FROM audit_log WHERE action = $1`, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// A person joins: the terminal asks, the browser signs in with an invite
// code, the page shows who is asking, and one click gives the terminal a
// token that acts as that person.
func TestJoin(t *testing.T) {
	w := testdb.NewWorld(t)
	w.Project(t, "web")
	ana := w.User(t, "ana", domain.RoleEngineer)
	s := startJoin(t, w, "web", "ana-mbp\x1b[2J<b>")
	if s.Path != "/connect" || s.ExpiresIn != 600 || s.Interval != 5 || !strings.HasPrefix(s.DeviceCode, "ztjoin_") {
		t.Fatalf("started %+v", s)
	}
	if p := poll(t, w, s.DeviceCode); p.Status != "pending" || p.Interval != 5 {
		t.Fatalf("first poll %+v", p)
	}
	if p := poll(t, w, s.DeviceCode); p.Status != "slow_down" || p.Interval != 10 {
		t.Fatalf("early poll %+v", p)
	}

	b := newBrowser(t, w)
	link := "/connect?code=" + s.UserCode
	r := b.get(link)
	if body := string(r.Body); r.Status != http.StatusOK || !strings.Contains(body, "Invite code") || strings.Contains(body, "ana-mbp") {
		t.Fatalf("signed out: %d %s", r.Status, body)
	}
	inv, err := w.Auth.CreateInvite(testdb.Ctx(t), w.Admin.P, ana.P.UserID)
	if err != nil {
		t.Fatal(err)
	}
	r = b.post("/connect/sign-in", url.Values{"invite": {" " + inv.Code + " "}, "code": {s.UserCode}})
	if r.Status != http.StatusSeeOther || r.Header.Get("Location") != "../connect?code="+s.UserCode {
		t.Fatalf("sign in: %d %v %s", r.Status, r.Header, r.Body)
	}
	set := r.Header.Get("Set-Cookie")
	for _, want := range []string{"__Host-zentri=zt_b_", "Path=/", "HttpOnly", "Secure", "SameSite=Lax"} {
		if !strings.Contains(set, want) {
			t.Errorf("cookie lacks %q", want)
		}
	}

	r = b.get(link)
	body := string(r.Body)
	for _, want := range []string{s.UserCode, "Connect this computer to web?", "ana-mbp[2J&lt;b&gt;", "macOS", "192.0.2.1", "@ana", "engineer", "Authorize</button>"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q:\n%s", want, body)
		}
	}
	// Opening the link, even signed in, approves nothing.
	w.Clock.Advance(time.Minute)
	if p := poll(t, w, s.DeviceCode); p.Status != "pending" {
		t.Fatalf("after opening the link: %+v", p)
	}

	if r := b.decide(s.UserCode, "authorize"); r.Status != http.StatusOK || !strings.Contains(string(r.Body), "is connected") {
		t.Fatalf("authorize: %d %s", r.Status, r.Body)
	}
	p := poll(t, w, s.DeviceCode)
	if p.Status != "approved" || p.Redeemed == nil || p.Redeemed.User.Handle != "ana" {
		t.Fatalf("after authorize: %+v", p)
	}
	me := w.Caller(t, p.Redeemed.Token)
	if me.P.Kind != domain.TokenUser || me.P.UserID != ana.P.UserID {
		t.Fatalf("token acts as %+v", me.P)
	}
	if again := poll(t, w, s.DeviceCode); again.Status != "expired" || again.Redeemed != nil {
		t.Fatalf("second collection: %+v", again)
	}
	if r := b.get(link); r.Status != http.StatusNotFound {
		t.Errorf("used code: %d", r.Status)
	}
	for _, action := range []string{"join.approve", "join.redeem"} {
		if n := audits(t, w, action); n != 1 {
			t.Errorf("%s audited %d times, want 1", action, n)
		}
	}
	for _, secret := range []string{s.DeviceCode, p.Redeemed.Token, b.cookie, inv.Code} {
		if strings.Contains(w.Logs.String(), secret) {
			t.Error("a secret reached the logs")
		}
	}
}

// A join link sent to someone else shows what it asks for, and ends in ten
// minutes whether or not it was approved. Cancel ends it at once.
func TestJoinLinkSentToVictim(t *testing.T) {
	w := testdb.NewWorld(t)
	w.Project(t, "web")
	ana := w.User(t, "ana", domain.RoleEngineer)
	b := newBrowser(t, w)
	b.signIn(ana)

	s := startJoin(t, w, "web", "not-anas-laptop")
	body := string(b.get("/connect?code=" + s.UserCode).Body)
	for _, want := range []string{"not-anas-laptop", "192.0.2.1", "If someone sent you this link, cancel."} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if r := b.decide(s.UserCode, "cancel"); r.Status != http.StatusOK {
		t.Fatalf("cancel: %d %s", r.Status, r.Body)
	}
	if p := poll(t, w, s.DeviceCode); p.Status != "denied" {
		t.Fatalf("after cancel: %+v", p)
	}
	if r := b.decide(s.UserCode, "authorize"); r.Status != http.StatusNotFound {
		t.Errorf("authorize after cancel: %d", r.Status)
	}
	if n := audits(t, w, "join.deny"); n != 1 {
		t.Errorf("join.deny audited %d times, want 1", n)
	}

	late, uncollected := startJoin(t, w, "web", "x"), startJoin(t, w, "web", "y")
	if r := b.decide(uncollected.UserCode, "authorize"); r.Status != http.StatusOK {
		t.Fatalf("authorize: %d", r.Status)
	}
	w.Clock.Advance(auth.JoinTTL)
	if r := b.decide(late.UserCode, "authorize"); r.Status != http.StatusNotFound {
		t.Errorf("authorize after ten minutes: %d", r.Status)
	}
	for _, d := range []string{late.DeviceCode, uncollected.DeviceCode, "ztjoin_unknown"} {
		if p := poll(t, w, d); p.Status != "expired" || p.Redeemed != nil {
			t.Errorf("late poll: %+v", p)
		}
	}
}

// Guesses at a user code run out, for one session and for one address.
func TestJoinCodeGuessingIsLimited(t *testing.T) {
	w := testdb.NewWorld(t)
	w.Project(t, "web")
	tries := func(b *browser) int {
		for n := 1; n <= 100; n++ {
			r := b.get("/connect?code=BBBB-BBBB")
			if r.Status == http.StatusTooManyRequests {
				if r.Header.Get("Retry-After") == "" {
					t.Error("no Retry-After")
				}
				return n - 1
			}
			if r.Status != http.StatusNotFound {
				t.Fatalf("guess %d: %d", n, r.Status)
			}
		}
		t.Fatal("no limit after 100 guesses")
		return 0
	}
	first := newBrowser(t, w)
	first.signIn(w.User(t, "ana", domain.RoleEngineer))
	if n := tries(first); n != 10 {
		t.Errorf("one session got %d guesses, want 10", n)
	}
	total := 11
	for _, h := range []string{"ben", "cat", "dan"} {
		b := newBrowser(t, w)
		b.signIn(w.User(t, h, domain.RoleEngineer))
		total += tries(b)
	}
	if total > 31 {
		t.Errorf("one address got %d guesses, want about 30", total)
	}
}

// Another site cannot press a button for a signed-in person.
func TestConnectRefusesForgedForms(t *testing.T) {
	w := testdb.NewWorld(t)
	w.Project(t, "web")
	ana, ben := w.User(t, "ana", domain.RoleEngineer), w.User(t, "ben", domain.RoleEngineer)
	b, other := newBrowser(t, w), newBrowser(t, w)
	b.signIn(ana)
	other.signIn(ben)
	s := startJoin(t, w, "web", "x")
	form := b.form()
	try := func(name, origin, token string, want int) {
		t.Helper()
		b.origin = origin
		r := b.post("/connect/decide", url.Values{"code": {s.UserCode}, "decision": {"authorize"}, "form": {token}})
		if r.Status != want {
			t.Errorf("%s: %d, want %d", name, r.Status, want)
		}
	}
	try("another site", "https://evil.example", form, http.StatusForbidden)
	try("no origin", "", form, http.StatusForbidden)
	try("a null origin", "null", form, http.StatusForbidden)
	try("plain http", "http://"+connectHost, form, http.StatusForbidden)
	try("no form token", "https://"+connectHost, "", http.StatusForbidden)
	try("another session's form token", "https://"+connectHost, other.form(), http.StatusForbidden)
	if p := poll(t, w, s.DeviceCode); p.Status != "pending" {
		t.Fatalf("a forged form decided the request: %+v", p)
	}

	// A sign-in form has no session, so its origin is what is checked.
	inv, err := w.Auth.CreateInvite(testdb.Ctx(t), w.Admin.P, ana.P.UserID)
	if err != nil {
		t.Fatal(err)
	}
	evil := newBrowser(t, w)
	evil.origin = "https://evil.example"
	if r := evil.post("/connect/sign-in", url.Values{"invite": {inv.Code}}); r.Status != http.StatusForbidden || evil.cookie != "" {
		t.Errorf("sign in from another site: %d", r.Status)
	}

	try("the page itself", "https://"+connectHost, form, http.StatusOK)
	out := newBrowser(t, w)
	if r := out.post("/connect/decide", url.Values{"code": {s.UserCode}, "decision": {"authorize"}}); r.Status != http.StatusUnauthorized {
		t.Errorf("signed out: %d, want 401", r.Status)
	}
}

// A browser session works on the pages and nowhere else, and a user token
// does not work on the pages.
func TestBrowserSessionStaysOnThePages(t *testing.T) {
	w := testdb.NewWorld(t)
	ana := w.User(t, "ana", domain.RoleAdmin)
	b := newBrowser(t, w)
	b.signIn(ana)
	if r := w.Do(t, "GET", "/v1/me", b.cookie, nil); r.Status != http.StatusUnauthorized {
		t.Errorf("session as a bearer token: %d, want 401", r.Status)
	}
	if r := b.get("/v1/me"); r.Status != http.StatusUnauthorized {
		t.Errorf("cookie on the API: %d, want 401", r.Status)
	}
	thief := newBrowser(t, w)
	thief.cookie = ana.Token
	if r := thief.get("/connect"); !strings.Contains(string(r.Body), "Invite code") {
		t.Error("a user token signed a browser in")
	}

	old := *b
	if r := b.post("/connect/sign-out", url.Values{"form": {b.form()}}); r.Status != http.StatusSeeOther || b.cookie != "" {
		t.Fatalf("sign out: %d, cookie kept: %v", r.Status, b.cookie != "")
	}
	if r := old.get("/connect"); !strings.Contains(string(r.Body), "Invite code") {
		t.Error("the session works after signing out")
	}
	if r := w.Do(t, "GET", "/v1/me", ana.Token, nil); r.Status != http.StatusOK {
		t.Errorf("signing out broke the person's own token: %d", r.Status)
	}
}

func TestBrowserSessionEnds(t *testing.T) {
	w := testdb.NewWorld(t)
	b := newBrowser(t, w)
	ana := w.User(t, "ana", domain.RoleEngineer)
	signedIn := func() bool { return strings.Contains(string(b.get("/connect").Body), "@ana") }

	b.signIn(ana)
	w.Clock.Advance(auth.BrowserTokenIdle - time.Hour)
	if !signedIn() {
		t.Fatal("ended before seven idle days")
	}
	w.Clock.Advance(auth.BrowserTokenIdle + time.Hour)
	if signedIn() {
		t.Error("works after seven idle days")
	}

	b.signIn(ana)
	for range 5 {
		w.Clock.Advance(auth.BrowserTokenTTL/5 - time.Minute)
		if !signedIn() {
			t.Fatal("ended before thirty days of use")
		}
	}
	w.Clock.Advance(5 * time.Minute)
	if signedIn() {
		t.Error("works after thirty days of use")
	}
}

// The terminal learns nothing about projects. The signed-in page says the
// name is unknown and offers no Authorize button.
func TestJoinUnknownProject(t *testing.T) {
	w := testdb.NewWorld(t)
	b := newBrowser(t, w)
	b.signIn(w.User(t, "ana", domain.RoleEngineer))
	s := startJoin(t, w, "nope", "x")
	body := string(b.get("/connect?code=" + s.UserCode).Body)
	if !strings.Contains(body, "no project named nope") || strings.Contains(body, "Authorize</button>") {
		t.Errorf("page: %s", body)
	}
	if r := b.decide(s.UserCode, "authorize"); r.Status != http.StatusNotFound {
		t.Errorf("authorize: %d, want 404", r.Status)
	}
	if p := poll(t, w, s.DeviceCode); p.Status == "approved" {
		t.Error("an unknown project was approved")
	}
	for _, bad := range []string{"", "Web", "a b", "../x"} {
		if r := w.Do(t, "POST", "/v1/join", "", map[string]any{"project": bad}); r.Status != http.StatusBadRequest {
			t.Errorf("project %q: %d, want 400", bad, r.Status)
		}
	}
}

func TestConnectPageHeaders(t *testing.T) {
	w := testdb.NewWorld(t)
	for _, r := range []testdb.Response{newBrowser(t, w).get("/connect"), newBrowser(t, w).get("/connect?code=x"),
		newBrowser(t, w).post("/connect/sign-in", url.Values{"invite": {"ztinv_wrong"}})} {
		csp := r.Header.Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'none'", "style-src 'sha256-", "form-action 'self'", "frame-ancestors 'none'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("policy %q lacks %q", csp, want)
			}
		}
		for h, want := range map[string]string{"X-Frame-Options": "DENY", "Cache-Control": "no-store", "Referrer-Policy": "same-origin", "X-Content-Type-Options": "nosniff"} {
			if got := r.Header.Get(h); got != want {
				t.Errorf("%s = %q, want %q", h, got, want)
			}
		}
		if strings.Contains(string(r.Body), "<script") || strings.Contains(string(r.Body), "ZgotmplZ") {
			t.Error("page has a script or a blocked value")
		}
	}
}

// Prune deletes what expired over an hour ago by the database's clock, and
// the application cannot delete anything else.
func TestPruneJoins(t *testing.T) {
	w := testdb.NewWorld(t)
	startJoin(t, w, "web", "x") // The fake clock is long past.
	fresh := startJoin(t, w, "web", "y")
	if _, err := w.Owner.Exec(testdb.Ctx(t), `UPDATE join_requests SET expires_at = now() WHERE device_code_hash = $1`, auth.Hash(fresh.DeviceCode)); err != nil {
		t.Fatal(err)
	}
	if n, err := w.Auth.PruneJoins(testdb.Ctx(t)); err != nil || n != 1 {
		t.Errorf("pruned %d, %v; want 1", n, err)
	}
	if _, err := w.App.Exec(testdb.Ctx(t), `DELETE FROM join_requests`); err == nil {
		t.Error("zentri_app can delete join requests")
	}
}
