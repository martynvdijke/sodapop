package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"
)

// fakeOIDCProvider is a minimal RS256 OIDC provider for callback tests.
type fakeOIDCProvider struct {
	server   *httptest.Server
	key      *rsa.PrivateKey
	clientID string
	mu       sync.Mutex
	nonces   map[string]string
}

func newFakeOIDCProvider(t *testing.T) *fakeOIDCProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	f := &fakeOIDCProvider{key: key, clientID: "sodapop", nonces: map[string]string{}}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (f *fakeOIDCProvider) handle(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                f.server.URL,
			"authorization_endpoint":                f.server.URL + "/authorize",
			"token_endpoint":                        f.server.URL + "/token",
			"jwks_uri":                              f.server.URL + "/keys",
			"response_types_supported":              []string{"code"},
			"subject_types_supported":               []string{"public"},
			"id_token_signing_alg_values_supported": []string{"RS256"},
			"scopes_supported":                      []string{"openid", "email", "profile", "groups"},
		})
	case "/keys":
		e := big.NewInt(int64(f.key.PublicKey.E)).Bytes()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "RSA", "kid": "test", "use": "sig", "alg": "RS256",
				"n": b64url(f.key.PublicKey.N.Bytes()), "e": b64url(e),
			}},
		})
	case "/authorize":
		q := r.URL.Query()
		code := RandomToken(8)
		f.mu.Lock()
		f.nonces[code] = q.Get("nonce")
		f.mu.Unlock()
		redirect, err := url.Parse(q.Get("redirect_uri"))
		if err != nil {
			http.Error(w, "bad redirect", http.StatusBadRequest)
			return
		}
		rq := redirect.Query()
		rq.Set("code", code)
		rq.Set("state", q.Get("state"))
		redirect.RawQuery = rq.Encode()
		http.Redirect(w, r, redirect.String(), http.StatusFound)
	case "/token":
		_ = r.ParseForm()
		code := r.PostForm.Get("code")
		f.mu.Lock()
		nonce := f.nonces[code]
		f.mu.Unlock()
		now := time.Now()
		claims := map[string]any{
			"iss":                f.server.URL,
			"sub":                "mobile-sub",
			"aud":                f.clientID,
			"exp":                now.Add(5 * time.Minute).Unix(),
			"iat":                now.Unix(),
			"nonce":              nonce,
			"email":              "oidc-mobile@example.com",
			"email_verified":     true,
			"name":               "OIDC Mobile",
			"preferred_username": "oidc_mobile",
			"groups":             []string{"community"},
		}
		header := b64url([]byte(`{"alg":"RS256","typ":"JWT","kid":"test"}`))
		payload, _ := json.Marshal(claims)
		signingInput := header + "." + b64url(payload)
		sum := sha256.Sum256([]byte(signingInput))
		sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, sum[:])
		if err != nil {
			http.Error(w, "sign", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "access-token",
			"token_type":   "Bearer",
			"expires_in":   300,
			"id_token":     signingInput + "." + b64url(sig),
		})
	default:
		http.NotFound(w, r)
	}
}

func configureOIDCTest(t *testing.T, s *Service) *fakeOIDCProvider {
	t.Helper()
	fake := newFakeOIDCProvider(t)
	s.Cfg.OIDCEnabled = true
	s.Cfg.OIDCIssuer = fake.server.URL
	s.Cfg.OIDCClientID = fake.clientID
	s.Cfg.OIDCClientSecret = "secret"
	s.Cfg.OIDCRedirectURL = "http://sodapop.test/auth/oidc/callback"
	s.Cfg.OIDCScopes = []string{"openid", "email", "profile", "groups"}
	if err := s.InitOIDC(context.Background()); err != nil {
		t.Fatalf("InitOIDC: %v", err)
	}
	return fake
}

func startOIDCLogin(t *testing.T, s *Service, query string) (*http.Request, *httptest.ResponseRecorder, *http.Cookie, *http.Cookie) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/auth/oidc/login"+query, nil)
	s.BeginLogin(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("BeginLogin status = %d: %s", rec.Code, rec.Body.String())
	}
	var stateCookie, mobileCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		switch c.Name {
		case oidcStateCookie:
			stateCookie = c
		case oidcMobileCookie:
			mobileCookie = c
		}
	}
	if stateCookie == nil {
		t.Fatal("BeginLogin did not set state cookie")
	}
	return req, rec, stateCookie, mobileCookie
}

func callbackFromAuthorize(t *testing.T, location string) *url.URL {
	t.Helper()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	resp, err := client.Get(location)
	if err != nil {
		t.Fatalf("authorize request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("authorize status = %d", resp.StatusCode)
	}
	callback, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || callback.Query().Get("code") == "" {
		t.Fatalf("callback location = %q, err = %v", resp.Header.Get("Location"), err)
	}
	return callback
}

func TestMobileOIDCCallbackRedirectsOneTimeCode(t *testing.T) {
	s, database := newTestService(t)
	fake := configureOIDCTest(t, s)
	_, login, stateCookie, mobileCookie := startOIDCLogin(t, s, "?mobile=1")
	if mobileCookie == nil || mobileCookie.Value != "1" || mobileCookie.MaxAge != oidcCookieMaxAge ||
		!mobileCookie.HttpOnly || mobileCookie.SameSite != http.SameSiteLaxMode || mobileCookie.Path != "/" {
		t.Fatalf("mobile cookie = %+v", mobileCookie)
	}
	if stateCookie.MaxAge != oidcCookieMaxAge {
		t.Fatalf("state MaxAge = %d, want %d", stateCookie.MaxAge, oidcCookieMaxAge)
	}
	location := login.Header().Get("Location")
	if location == "" || location[:len(fake.server.URL)] != fake.server.URL {
		t.Fatalf("authorize location = %q", location)
	}
	callback := callbackFromAuthorize(t, location)

	cbReq := httptest.NewRequest(http.MethodGet, callback.RequestURI(), nil)
	cbReq.AddCookie(stateCookie)
	cbReq.AddCookie(mobileCookie)
	rec := httptest.NewRecorder()
	if err := s.CompleteLogin(context.Background(), rec, cbReq); err != nil {
		t.Fatalf("CompleteLogin: %v", err)
	}
	if rec.Code != http.StatusFound {
		t.Fatalf("callback status = %d: %s", rec.Code, rec.Body.String())
	}
	target, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if target.Scheme != "sodapop" || target.Host != "auth" {
		t.Fatalf("callback redirect = %q", target.String())
	}
	code := target.Query().Get("code")
	if code == "" || target.Query().Get("error") != "" {
		t.Fatalf("callback redirect = %q, want one-time code", target.String())
	}
	cleared := map[string]bool{}
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge < 0 {
			cleared[c.Name] = true
		}
	}
	if !cleared[oidcStateCookie] || !cleared[oidcMobileCookie] {
		t.Fatalf("cleared cookies = %v, want state and mobile cleared", cleared)
	}

	var storedUserID, storedHash, expiresText string
	var usedAt *string
	if err := database.SQL.QueryRowContext(context.Background(),
		`SELECT user_id, code_hash, expires_at, used_at FROM mobile_auth_codes WHERE code_hash = ?`,
		HashToken(code)).Scan(&storedUserID, &storedHash, &expiresText, &usedAt); err != nil {
		t.Fatalf("lookup code: %v", err)
	}
	if storedUserID == "" || storedHash != HashToken(code) || usedAt != nil {
		t.Fatalf("stored code user=%q hash=%q used=%v", storedUserID, storedHash, usedAt)
	}
	expires, err := time.Parse(time.RFC3339, expiresText)
	if err != nil {
		t.Fatal(err)
	}
	if delta := time.Until(expires); delta < time.Minute || delta > 3*time.Minute {
		t.Fatalf("code lifetime = %v, want ~2m", delta)
	}
	u, err := s.ConsumeMobileAuthCode(context.Background(), code)
	if err != nil {
		t.Fatalf("ConsumeMobileAuthCode: %v", err)
	}
	if u.ID != storedUserID || u.Email != "oidc-mobile@example.com" {
		t.Fatalf("consumed user = %+v", u)
	}
	if _, err := s.ConsumeMobileAuthCode(context.Background(), code); err != ErrInvalidMobileAuthCode {
		t.Fatalf("replay error = %v, want ErrInvalidMobileAuthCode", err)
	}
}

func TestMobileOIDCCallbackFailureRedirectsAndClearsCookies(t *testing.T) {
	s, database := newTestService(t)
	configureOIDCTest(t, s)
	_, _, stateCookie, mobileCookie := startOIDCLogin(t, s, "?mobile=1")

	cbReq := httptest.NewRequest(http.MethodGet, "/auth/oidc/callback?state=wrong&code=abc", nil)
	cbReq.AddCookie(stateCookie)
	cbReq.AddCookie(mobileCookie)
	rec := httptest.NewRecorder()
	if err := s.CompleteLogin(context.Background(), rec, cbReq); err != nil {
		t.Fatalf("CompleteLogin returned error: %v", err)
	}
	if rec.Code != http.StatusFound {
		t.Fatalf("callback status = %d", rec.Code)
	}
	target, err := url.Parse(rec.Header().Get("Location"))
	if err != nil || target.Scheme != "sodapop" || target.Host != "auth" || target.Query().Get("error") == "" {
		t.Fatalf("failure redirect = %q, err = %v", rec.Header().Get("Location"), err)
	}
	cleared := map[string]bool{}
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge < 0 {
			cleared[c.Name] = true
		}
	}
	if !cleared[oidcStateCookie] || !cleared[oidcMobileCookie] {
		t.Fatalf("cleared cookies = %v", cleared)
	}
	var n int
	if err := database.SQL.QueryRowContext(context.Background(),
		`SELECT count(*) FROM mobile_auth_codes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("mobile auth codes = %d, want 0", n)
	}
}

func TestNonMobileOIDCCallbackStillSetsSession(t *testing.T) {
	s, _ := newTestService(t)
	configureOIDCTest(t, s)
	_, login, stateCookie, _ := startOIDCLogin(t, s, "")
	callback := callbackFromAuthorize(t, login.Header().Get("Location"))
	cbReq := httptest.NewRequest(http.MethodGet, callback.RequestURI(), nil)
	cbReq.AddCookie(stateCookie)
	rec := httptest.NewRecorder()
	if err := s.CompleteLogin(context.Background(), rec, cbReq); err != nil {
		t.Fatalf("CompleteLogin: %v", err)
	}
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/" {
		t.Fatalf("callback redirect = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	foundSession := false
	for _, c := range rec.Result().Cookies() {
		if c.Name == SessionCookie && c.Value != "" {
			foundSession = true
		}
	}
	if !foundSession {
		t.Fatal("non-mobile callback did not set session cookie")
	}
}
