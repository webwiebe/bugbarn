package api

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

const (
	oidcStateCookie  = "bugbarn_oidc_state"
	oidcNonceCookie  = "bugbarn_oidc_nonce"
	oidcReturnCookie = "bugbarn_oidc_return"
	oidcRetryCookie  = "bugbarn_oidc_retry"
	oidcCookieTTL    = 10 * time.Minute
	oidcRetryTTL     = 2 * time.Minute
)

// Fixed codes the sign-in page maps to a message. Nothing from the provider or
// the URL is ever shown.
const (
	oidcCodeExpired     = "expired"
	oidcCodeFailed      = "failed"
	oidcCodeUnavailable = "unavailable"
	oidcCodeDenied      = "access_denied"
)

// wantsHTML reports whether the request is a browser navigation. API clients
// keep the plain status answers.
func wantsHTML(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

// oidcFailure ends a failed sign-in step. A browser lands on the app's sign-in
// page with a fixed error code; any other client gets the plain status answer.
// The reason stays in the log.
func (s *Server) oidcFailure(w http.ResponseWriter, r *http.Request, code, reason, plain string, status int) {
	s.logger.Warn("oidc: sign-in failed", "code", code, "reason", reason)
	if !wantsHTML(r) {
		http.Error(w, plain, status)
		return
	}
	clearOIDCFlowCookies(w, s.secureCookie(r), oidcStateCookie, oidcNonceCookie, oidcReturnCookie, oidcRetryCookie)
	http.Redirect(w, r, "/app/?oidc_error="+url.QueryEscape(code), http.StatusFound)
}

// oidcStaleFlow answers a callback whose state or nonce no longer matches (an
// expired flow, a second tab, the back button). A browser with a live session
// goes to the page it wanted. Otherwise sign-in restarts once, keeping that
// page; a short-lived cookie stops a second restart, so a failing flow ends on
// the sign-in page with the "expired" code instead of looping.
func (s *Server) oidcStaleFlow(w http.ResponseWriter, r *http.Request, reason, plain string) {
	if !wantsHTML(r) {
		s.oidcFailure(w, r, oidcCodeExpired, reason, plain, http.StatusBadRequest)
		return
	}
	secure := s.secureCookie(r)
	returnTo := s.readReturnTo(r)
	if _, ok := s.resolveSession(r); ok {
		s.logger.Info("oidc: stale callback with a live session", "reason", reason)
		clearOIDCFlowCookies(w, secure, oidcStateCookie, oidcNonceCookie, oidcReturnCookie, oidcRetryCookie)
		http.Redirect(w, r, returnTo, http.StatusFound)
		return
	}
	if _, err := r.Cookie(oidcRetryCookie); err == nil {
		s.oidcFailure(w, r, oidcCodeExpired, reason+" (after restart)", plain, http.StatusBadRequest)
		return
	}
	s.logger.Warn("oidc: stale callback, restarting sign-in", "reason", reason)
	retry := oidcShortLivedCookie(oidcRetryCookie, "1", secure)
	retry.MaxAge = int(oidcRetryTTL.Seconds())
	http.SetCookie(w, retry)
	q := url.Values{}
	if returnTo != "/" {
		q.Set("return_to", returnTo)
	}
	http.Redirect(w, r, "/api/v1/oidc/login?"+q.Encode(), http.StatusFound)
}

// sanitizeReturnTo constrains a caller-supplied post-login redirect to a safe,
// same-origin relative path so it can't be turned into an open redirect or a
// header-injection vector. Anything that isn't a plain "/…" path (absolute URLs,
// protocol-relative "//host", backslashes, control characters, or over-long values) collapses to "/".
func sanitizeReturnTo(raw string) string {
	if raw == "" || len(raw) > 512 {
		return "/"
	}
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return "/"
	}
	if strings.Contains(raw, "://") || strings.ContainsRune(raw, '\\') {
		return "/"
	}
	// Browsers strip tabs and newlines inside a URL, so "/\t/host" would read
	// as "//host". Any control character collapses the path.
	for _, c := range raw {
		if c < 0x20 || c == 0x7f {
			return "/"
		}
	}
	return raw
}

// readReturnTo recovers the post-login redirect stashed by oidcLogin, defaulting
// to "/" and re-sanitizing defensively.
func (s *Server) readReturnTo(r *http.Request) string {
	c, err := r.Cookie(oidcReturnCookie)
	if err != nil || c.Value == "" {
		return "/"
	}
	decoded, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return "/"
	}
	return sanitizeReturnTo(string(decoded))
}

// oidcLogin starts the OIDC authorization-code flow by redirecting the browser
// to the iambarn authorize endpoint. State + nonce are stored in short-lived,
// HttpOnly cookies and checked on the callback.
func (s *Server) oidcLogin(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		http.Error(w, "oidc not configured", http.StatusNotFound)
		return
	}
	state := randomToken()
	nonce := randomToken()
	// PKCE also on this confidential client: the S256 challenge binds the
	// authorization code to this flow, hardening against code injection.
	verifier := oauth2.GenerateVerifier()
	// Allow the SPA to ask iambarn to re-prompt (e.g. after we rejected the
	// previous identity for not having access). Only the two standard OIDC
	// values are accepted.
	prompt := ""
	switch r.URL.Query().Get("prompt") {
	case "login":
		prompt = "login"
	case "select_account":
		prompt = "select_account"
	case "none":
		// Silent re-auth for the widget "reconnect" flow: iambarn issues a code
		// without UI when the SSO session is still alive, or returns
		// error=login_required — which the callback escalates to an interactive
		// login so the user's on-demand reconnect still completes.
		prompt = "none"
	}
	returnTo := sanitizeReturnTo(r.URL.Query().Get("return_to"))
	authURL, err := s.oidc.AuthorizeURL(state, nonce, prompt, verifier)
	if err != nil {
		s.oidcFailure(w, r, oidcCodeUnavailable, "build authorize url: "+err.Error(), "oidc unavailable", http.StatusServiceUnavailable)
		return
	}
	secure := s.secureCookie(r)
	// The state cookie carries the PKCE verifier alongside the state value;
	// both are matched/consumed on the callback.
	http.SetCookie(w, oidcShortLivedCookie(oidcStateCookie, state+"|"+verifier, secure))
	http.SetCookie(w, oidcShortLivedCookie(oidcNonceCookie, nonce, secure))
	http.SetCookie(w, oidcShortLivedCookie(oidcReturnCookie,
		base64.RawURLEncoding.EncodeToString([]byte(returnTo)), secure))
	http.Redirect(w, r, authURL, http.StatusFound)
}

// splitStateCookie separates the state value and PKCE verifier stored
// together in the state cookie ("state|verifier").
func splitStateCookie(value string) (state, verifier string) {
	state, verifier, _ = strings.Cut(value, "|")
	return state, verifier
}

// clearOIDCFlowCookies expires the short-lived state, nonce and return cookies.
func clearOIDCFlowCookies(w http.ResponseWriter, secure bool, names ...string) {
	for _, name := range names {
		http.SetCookie(w, oidcShortLivedCookie(name, "", secure))
	}
}

// oidcCallbackState returns the PKCE verifier when the state cookie matches the
// state in the redirect, and false once it has answered the request.
func (s *Server) oidcCallbackState(w http.ResponseWriter, r *http.Request) (string, bool) {
	stateCookie, err := r.Cookie(oidcStateCookie)
	var cookieState, verifier string
	if err == nil {
		cookieState, verifier = splitStateCookie(stateCookie.Value)
	}
	if err != nil || cookieState == "" || cookieState != r.URL.Query().Get("state") {
		s.oidcStaleFlow(w, r, "state mismatch", "oidc state mismatch")
		return "", false
	}
	return verifier, true
}

// oidcCallbackError answers an error redirect from the IdP. A prompt=none silent
// re-auth that found no live IAMBarn session comes back with an error and no
// code. For the interaction-required family it escalates to an interactive login
// (preserving return_to) so the reconnect completes; any other error returns the
// user to the app root with a marker.
func (s *Server) oidcCallbackError(w http.ResponseWriter, r *http.Request, oidcErr string) {
	secure := s.secureCookie(r)
	clearOIDCFlowCookies(w, secure, oidcStateCookie, oidcNonceCookie)
	switch oidcErr {
	case "login_required", "interaction_required", "consent_required", "account_selection_required":
		q := url.Values{}
		if rt := s.readReturnTo(r); rt != "/" {
			q.Set("return_to", rt)
		}
		clearOIDCFlowCookies(w, secure, oidcReturnCookie)
		http.Redirect(w, r, "/api/v1/oidc/login?"+q.Encode(), http.StatusFound)
	default:
		clearOIDCFlowCookies(w, secure, oidcReturnCookie, oidcRetryCookie)
		s.logger.Warn("oidc: provider returned an error", "error", oidcErr)
		http.Redirect(w, r, "/app/?oidc_error="+url.QueryEscape(oidcErrorCode(oidcErr)), http.StatusFound)
	}
}

// oidcErrorCode maps an error the provider returned to one of the fixed codes.
func oidcErrorCode(providerErr string) string {
	switch providerErr {
	case "access_denied":
		return oidcCodeDenied
	case "server_error", "temporarily_unavailable":
		return oidcCodeUnavailable
	default:
		return oidcCodeFailed
	}
}

// oidcCallbackDenied answers a valid login that the allow list refuses. It clears
// the short-lived cookies first so the SPA's "Switch account" button starts a
// clean flow.
func (s *Server) oidcCallbackDenied(w http.ResponseWriter, r *http.Request, claims auth.Claims) {
	s.logger.Warn("oidc: access denied",
		"sub", claims.Subject, "organization_id", claims.OrganizationID, "groups", claims.Groups, "roles", claims.Roles)
	clearOIDCFlowCookies(w, s.secureCookie(r), oidcStateCookie, oidcNonceCookie, oidcReturnCookie, oidcRetryCookie)
	q := url.Values{}
	if s.oidc.WrongOrganization(claims) {
		q.Set("oidc_error", "wrong_organization")
	} else {
		q.Set("oidc_error", "access_denied")
	}
	if id := claims.PreferredName(); id != "" {
		q.Set("identity", id)
	}
	http.Redirect(w, r, "/app/?"+q.Encode(), http.StatusFound)
}

// oidcCallback handles the redirect back from iambarn. On success it issues a
// local session cookie that authenticates the browser for the SPA.
func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) {
	if s.oidc == nil {
		http.Error(w, "oidc not configured", http.StatusNotFound)
		return
	}
	verifier, ok := s.oidcCallbackState(w, r)
	if !ok {
		return
	}
	if oidcErr := r.URL.Query().Get("error"); oidcErr != "" {
		s.oidcCallbackError(w, r, oidcErr)
		return
	}
	nonceCookie, err := r.Cookie(oidcNonceCookie)
	if err != nil || nonceCookie.Value == "" {
		s.oidcStaleFlow(w, r, "nonce missing", "oidc nonce missing")
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		s.oidcFailure(w, r, oidcCodeFailed, "code missing", "oidc code missing", http.StatusBadRequest)
		return
	}
	result, err := s.oidc.ExchangeFull(r.Context(), code, nonceCookie.Value, verifier)
	if err != nil {
		s.oidcFailure(w, r, oidcCodeFailed, "exchange failed: "+err.Error(), "oidc exchange failed", http.StatusUnauthorized)
		return
	}
	if !s.oidc.Allowed(result.Claims) {
		s.oidcCallbackDenied(w, r, result.Claims)
		return
	}
	if s.sessions == nil {
		s.oidcFailure(w, r, oidcCodeUnavailable, "sessions not configured", "session unavailable", http.StatusServiceUnavailable)
		return
	}
	s.oidcCallbackSession(w, r, result)
}

// oidcCallbackSession stores the login server-side, sets the session cookies and
// returns the browser to where it started the flow.
func (s *Server) oidcCallbackSession(w http.ResponseWriter, r *http.Request, result auth.ExchangeResult) {
	claims := result.Claims
	username := claims.PreferredName()
	if username == "" {
		username = "oidc-user"
	}
	// Persist the tokens + claims snapshot server-side; the cookie is only an
	// opaque handle. On a CQRS reader this Create is delegated to the writer.
	claimsJSON, _ := json.Marshal(claims)
	handle, expires, err := s.createWebSession(r.Context(), domain.WebSession{
		Username:        username,
		AuthMethod:      domain.WebSessionAuthOIDC,
		IdpSub:          claims.Subject,
		IdpSid:          claims.SessionID,
		IDToken:         result.IDToken,
		AccessToken:     result.AccessToken,
		RefreshToken:    result.RefreshToken,
		AccessExpiresAt: result.ExpiresAt.UTC(),
		ClaimsJSON:      string(claimsJSON),
	})
	if err != nil {
		s.logger.Error("oidc: create session failed", "error", err)
		if !wantsHTML(r) {
			http.Error(w, "session unavailable", http.StatusServiceUnavailable)
			return
		}
		clearOIDCFlowCookies(w, s.secureCookie(r), oidcStateCookie, oidcNonceCookie, oidcReturnCookie, oidcRetryCookie)
		http.Redirect(w, r, "/app/?oidc_error="+oidcCodeUnavailable, http.StatusFound)
		return
	}
	secure := s.secureCookie(r)
	http.SetCookie(w, auth.SessionCookie(handle, expires, secure))
	http.SetCookie(w, s.sessions.CSRFCookie(handle, expires, secure))
	// Non-HttpOnly hint so the SPA can show OIDC-specific UI (e.g. the
	// IAMBarn profile link) only for sessions that actually came from
	// iambarn. Same expiry as the session.
	http.SetCookie(w, &http.Cookie{
		Name:    "bugbarn_auth_method",
		Value:   "oidc",
		Path:    "/",
		Expires: expires,
		Secure:  secure,
		// Strict matches the session/CSRF cookies. The short-lived OIDC
		// state/nonce cookies intentionally stay Lax because they must
		// survive the cross-site top-level redirect back from the IdP.
		SameSite: http.SameSiteStrictMode,
	})
	// Return the browser where it started the flow (e.g. #/account for a widget
	// reconnect), defaulting to the app root.
	returnTo := s.readReturnTo(r)
	clearOIDCFlowCookies(w, secure, oidcStateCookie, oidcNonceCookie, oidcReturnCookie, oidcRetryCookie)
	http.Redirect(w, r, returnTo, http.StatusFound)
}

// oidcLoggedOut is the landing endpoint for the IdP's RP-initiated logout
// redirect (the post_logout_redirect_uri registered on the OIDC client and
// handed to the hosted IAMBarn widgets). The hosted "Log out" ends the IAMBarn
// session but never touches this barn's own cookies, so we clear the local
// session/CSRF/auth-method cookies here before returning the user to the app.
// No auth is required — the session may already be gone.
func (s *Server) oidcLoggedOut(w http.ResponseWriter, r *http.Request) {
	secure := s.secureCookie(r)
	// Delete the server-side row too (best-effort): the IdP session is dead,
	// so the local session must not outlive it.
	if cookie, err := r.Cookie("bugbarn_session"); err == nil && cookie.Value != "" && s.sessionStore != nil {
		s.deleteSessionRow(r.Context(), auth.HashSessionHandle(cookie.Value))
	}
	http.SetCookie(w, auth.ClearSessionCookie(secure))
	http.SetCookie(w, auth.ClearCSRFCookie(secure))
	// Clear the auth-method hint set by the OIDC callback (mirrors logout()).
	http.SetCookie(w, &http.Cookie{
		Name:     "bugbarn_auth_method",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/", http.StatusFound)
}

func oidcShortLivedCookie(name, value string, secure bool) *http.Cookie {
	maxAge := int(oidcCookieTTL.Seconds())
	if value == "" {
		maxAge = -1
	}
	return &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
	}
}

func randomToken() string {
	buf := make([]byte, 24)
	_, _ = rand.Read(buf)
	return base64.RawURLEncoding.EncodeToString(buf)
}
