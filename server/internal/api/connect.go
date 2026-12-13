// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed" // The page and its style.
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"zentri.dev/zentri/server/internal/apperr"
	"zentri.dev/zentri/server/internal/auth"
)

// The browser pages of zt join (ADR-0028). They are plain HTML forms: no
// script runs on them, and the content policy allows none.

//go:embed connect.html
var connectHTML string

//go:embed connect.css
var connectCSS string

var (
	connectPage = template.Must(template.New("connect").Parse(connectHTML))
	// connectPolicy allows this page's one style sheet, forms that post back
	// here, and nothing else.
	connectPolicy = func() string {
		sum := sha256.Sum256([]byte(connectCSS))
		return "default-src 'none'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) +
			"'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'"
	}()
)

// Cookie names. The __Host- prefix makes a browser refuse the cookie unless
// it is Secure, names no Domain, and covers the whole host. Plain http on
// loopback cannot carry it, so that case has a name of its own.
const (
	browserCookie      = "__Host-zentri"
	browserCookieLocal = "zentri-loopback"
)

type joinRequest struct {
	Project  string `json:"project"`
	Computer string `json:"computer"`
	System   string `json:"system"`
}

type joinStarted struct {
	DeviceCode string `json:"device_code"`
	UserCode   string `json:"user_code"`
	Path       string `json:"path"`
	ExpiresIn  int    `json:"expires_in"`
	Interval   int    `json:"interval"`
}

func startJoin(c *call) (int, any, error) {
	if ok, wait := c.s.joinLimit.Allow(clientIP(c.r)); !ok {
		c.s.d.Metrics.RateLimited("join")
		return 0, nil, retryAfter(wait)
	}
	var in joinRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Auth.StartJoin(c.r.Context(), auth.JoinStart{
		Project: in.Project, Computer: in.Computer, System: in.System, Address: clientIP(c.r)})
	if err != nil {
		return 0, nil, err
	}
	return http.StatusCreated, joinStarted{DeviceCode: out.DeviceCode, UserCode: out.UserCode, Path: "/connect",
		ExpiresIn: int(out.ExpiresIn / time.Second), Interval: int(out.Interval / time.Second)}, nil
}

type joinPollRequest struct {
	DeviceCode string `json:"device_code"`
}

type joinPolled struct {
	Status   auth.JoinStatus `json:"status"`
	Interval int             `json:"interval,omitempty"`
	Redeemed *auth.Redeemed  `json:"redeemed,omitempty"`
}

func pollJoin(c *call) (int, any, error) {
	var in joinPollRequest
	if err := c.decode(&in); err != nil {
		return 0, nil, err
	}
	out, err := c.s.d.Auth.PollJoin(c.r.Context(), in.DeviceCode)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, joinPolled{Status: out.Status, Interval: int(out.Interval / time.Second), Redeemed: out.Redeemed}, nil
}

// pageCall is one request to a page.
type pageCall struct {
	call
	cookie string // the session cookie, when it signed the caller in
}

// pageView is what connect.html shows.
type pageView struct {
	View    string // sign-in, ask, decide, or message
	Title   string
	Problem string
	Message string
	Code    string
	Join    auth.JoinRequest

	// render fills in the rest.
	Base   string
	Handle string
	Role   string
	Form   string
	Style  template.CSS
}

// page serves one browser route. Unlike the JSON routes it takes its session
// from the cookie, so it also checks what a cookie needs: a form post must
// come from this site, and carry the token of the session it acts for. A
// route with an action runs h only for a signed-in person, and shows anyone
// else the sign-in form.
func page(action auth.Action, h func(c *pageCall) error) func(s *Server) http.Handler {
	return func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
			c := &pageCall{call: call{s: s, w: w, r: r, route: Route{Action: action}}}
			if err := c.serve(h); err != nil {
				c.fail(err)
			}
		})
	}
}

func (c *pageCall) serve(h func(c *pageCall) error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("api: panic: %v", v)
		}
	}()
	post := c.r.Method == http.MethodPost
	if post {
		if err := sameOrigin(c.r); err != nil {
			return err
		}
	}
	if err := c.r.ParseForm(); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return err
		}
		return apperr.Invalid("The form could not be read.")
	}
	if c.route.Action == "" {
		return h(c)
	}
	if err := c.signIn(); err != nil {
		return err
	}
	if c.cookie == "" {
		status := http.StatusOK
		if post {
			status = http.StatusUnauthorized
		}
		return c.render(status, c.signInView(""))
	}
	if post && subtle.ConstantTimeCompare([]byte(c.r.PostForm.Get("form")), []byte(formToken(c.cookie))) != 1 {
		return &apperr.Error{Status: http.StatusForbidden, Code: "bad_form", Message: "This form is out of date. Go back and try again."}
	}
	if _, err := c.authorize(c.orgResource()); err != nil {
		return err
	}
	return h(c)
}

// signIn reads the session cookie. A cookie that no longer works is the same
// as none, but counts against the caller's address, as a bad bearer token
// does.
func (c *pageCall) signIn() error {
	name, _ := cookieFor(c.r)
	ck, err := c.r.Cookie(name)
	if err != nil {
		return nil //nolint:nilerr // No cookie: not signed in.
	}
	p, err := c.s.d.Auth.AuthenticateBrowser(c.r.Context(), ck.Value)
	if err != nil {
		if _, isApp := apperr.As(err); !isApp {
			return err
		}
		return c.s.limitIP(c.r)
	}
	if ok, wait := c.s.userLimit.Allow(hex.EncodeToString(p.TokenHash)); !ok {
		c.s.d.Metrics.RateLimited("user_token")
		return retryAfter(wait)
	}
	c.p, c.cookie = p, ck.Value
	return nil
}

func (c *pageCall) signInView(problem string) pageView {
	return pageView{View: "sign-in", Title: "Sign in to " + c.r.Host, Problem: problem, Code: c.r.Form.Get("code")}
}

func (c *pageCall) render(status int, v pageView) error {
	v.Base = "connect"
	if strings.HasPrefix(c.r.URL.Path, "/connect/") {
		v.Base = "../connect"
	}
	v.Style = template.CSS(connectCSS) //nolint:gosec // G203: this file's own style sheet.
	if c.cookie != "" {
		v.Handle, v.Role, v.Form = c.p.Handle, string(c.p.Role), formToken(c.cookie)
	}
	var b bytes.Buffer
	if err := connectPage.Execute(&b, v); err != nil {
		return fmt.Errorf("api: render page: %w", err)
	}
	c.headers()
	c.w.Header().Set("Content-Type", "text/html; charset=utf-8")
	c.w.WriteHeader(status)
	_, _ = c.w.Write(b.Bytes())
	return nil
}

func (c *pageCall) headers() {
	h := c.w.Header()
	h.Set("Content-Security-Policy", connectPolicy)
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	// Not no-referrer: with it a browser sends "Origin: null" on a form post,
	// and sameOrigin would refuse this page's own forms.
	h.Set("Referrer-Policy", "same-origin")
}

// redirect sends the browser to the connect page. The location is relative,
// so it works behind a proxy that serves the coordinator under a path.
func (c *pageCall) redirect(code string) {
	to := "../connect"
	if code != "" {
		to += "?" + url.Values{"code": {code}}.Encode()
	}
	c.headers()
	c.w.Header().Set("Location", to)
	c.w.WriteHeader(http.StatusSeeOther)
}

// fail shows an error as a page. An internal error shows no detail, and
// observe logs it.
func (c *pageCall) fail(err error) {
	var rl rateLimited
	if errors.As(err, &rl) {
		c.w.Header().Set("Retry-After", strconv.Itoa(int(rl.wait/time.Second)+1))
	}
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		err = apperr.TooLarge()
	}
	v := pageView{View: "message", Title: "Something went wrong"}
	ae, ok := apperr.As(err)
	if !ok {
		requestInfo(c.r).err = err
		ae = &apperr.Error{Status: http.StatusInternalServerError, Message: "The server had a problem. Try again in a minute."}
	}
	v.Message = ae.Message
	if ae.Status == http.StatusTooManyRequests {
		v.Title, v.Message = "Too many tries", "Wait a minute, then try again."
	}
	if rerr := c.render(ae.Status, v); rerr != nil {
		http.Error(c.w, "internal error", http.StatusInternalServerError)
	}
}

// loopbackHTTP reports a plain http request to this machine itself, which is
// the one place a page works without https.
func loopbackHTTP(r *http.Request) bool {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return r.TLS == nil && LoopbackAddr(net.JoinHostPort(strings.Trim(host, "[]"), "0"))
}

// cookieFor names the session cookie for this request and says whether it is
// Secure.
func cookieFor(r *http.Request) (name string, secure bool) {
	if loopbackHTTP(r) {
		return browserCookieLocal, false
	}
	return browserCookie, true
}

func sessionCookie(r *http.Request, value string, maxAge time.Duration) *http.Cookie {
	name, secure := cookieFor(r)
	//nolint:gosec // G124: Secure is off only on loopback, where http is allowed and a browser would drop the cookie.
	c := &http.Cookie{Name: name, Value: value, Path: "/", MaxAge: int(maxAge / time.Second),
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteLaxMode}
	if maxAge <= 0 {
		c.MaxAge = -1
	}
	return c
}

// sameOrigin refuses a form post that another site sent, and any post over
// plain http beyond loopback. The proxy in front of a coordinator ends TLS,
// so the browser's Origin header is what says https.
func sameOrigin(r *http.Request) error {
	u, err := url.Parse(r.Header.Get("Origin"))
	if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
		return &apperr.Error{Status: http.StatusForbidden, Code: "cross_origin", Message: "This form was not sent from this site."}
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !loopbackHTTP(r)) {
		return &apperr.Error{Status: http.StatusForbidden, Code: "insecure", Message: "Open this page with https to sign in."}
	}
	return nil
}

// formToken ties a form to the session it was shown to. It comes from the
// cookie, which another site can make a browser send but cannot read.
func formToken(cookie string) string {
	sum := sha256.Sum256([]byte("zentri form\x00" + cookie))
	return hex.EncodeToString(sum[:])
}

// limitUserCode counts one try at a user code, right or wrong.
func (c *pageCall) limitUserCode() error {
	if ok, wait := c.s.joinCodeIPLimit.Allow(clientIP(c.r)); !ok {
		c.s.d.Metrics.RateLimited("join_code")
		return retryAfter(wait)
	}
	if ok, wait := c.s.joinCodeLimit.Allow(hex.EncodeToString(c.p.TokenHash)); !ok {
		c.s.d.Metrics.RateLimited("join_code")
		return retryAfter(wait)
	}
	return nil
}

// getConnect shows the request behind ?code=, or asks for a code. It changes
// nothing: only the Authorize button does.
func getConnect(c *pageCall) error {
	code := c.r.Form.Get("code")
	if code == "" {
		return c.render(http.StatusOK, pageView{View: "ask", Title: "Connect a computer"})
	}
	if err := c.limitUserCode(); err != nil {
		return err
	}
	j, err := c.s.d.Auth.LookupJoin(c.r.Context(), c.p, code)
	if ae, ok := apperr.As(err); ok {
		return c.render(ae.Status, pageView{View: "ask", Title: "Connect a computer", Problem: ae.Message})
	}
	if err != nil {
		return err
	}
	v := pageView{View: "decide", Title: "Connect this computer to " + j.Project + "?", Join: j}
	if j.ProjectID == nil {
		v.Problem = "This server has no project named " + j.Project + ". Check the name, or ask your Zentri admin."
	}
	return c.render(http.StatusOK, v)
}

// signInConnect spends an invite code on a browser session.
func signInConnect(c *pageCall) error {
	if err := c.s.limitIP(c.r); err != nil {
		return err
	}
	red, err := c.s.d.Auth.SignInWithInvite(c.r.Context(), strings.TrimSpace(c.r.PostForm.Get("invite")))
	if ae, ok := apperr.As(err); ok {
		return c.render(ae.Status, c.signInView("That invite code does not work. It may be used or expired. Ask your admin for a new one."))
	}
	if err != nil {
		return err
	}
	http.SetCookie(c.w, sessionCookie(c.r, red.Token, auth.BrowserTokenTTL))
	c.redirect(c.r.PostForm.Get("code"))
	return nil
}

// decideConnect authorizes or cancels a request.
func decideConnect(c *pageCall) error {
	decision := c.r.PostForm.Get("decision")
	if decision != "authorize" && decision != "cancel" {
		return apperr.Invalid("Choose Authorize or Cancel.")
	}
	if err := c.limitUserCode(); err != nil {
		return err
	}
	j, err := c.s.d.Auth.DecideJoin(c.r.Context(), c.p, c.r.PostForm.Get("code"), decision == "authorize")
	if err != nil {
		return err
	}
	v := pageView{View: "message", Title: "Cancelled", Message: "Nothing was connected. You can close this page."}
	if decision == "authorize" {
		v.Title, v.Message = j.Computer+" is connected", "Go back to your terminal. You can close this page."
	}
	return c.render(http.StatusOK, v)
}

// signOutConnect ends the browser session. It does not touch the tokens of
// the computers the person connected.
func signOutConnect(c *pageCall) error {
	if _, err := c.s.d.Auth.RevokeToken(c.r.Context(), c.p, c.p.TokenID); err != nil {
		return err
	}
	http.SetCookie(c.w, sessionCookie(c.r, "", 0))
	c.redirect("")
	return nil
}
