package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const HeaderAPIKey = "x-bugbarn-api-key"

// DBKeyLookup is called by Authorizer.ValidWithDB to check whether a SHA-256
// hex digest exists in the database. Returning (false, nil) means "not found".
// Deprecated: use DBKeyLookupWithProject instead.
type DBKeyLookup func(ctx context.Context, keySHA256 string) (bool, error)

// DBKeyLookupWithProject is called by Authorizer.ValidWithProject to look up an
// API key's project association and scope. Returns (projectID, scope, true, nil)
// on match, (0, "", false, nil) when not found.
type DBKeyLookupWithProject func(ctx context.Context, keySHA256 string) (projectID int64, scope string, found bool, err error)

// DBKeyLookupIdentity is DBKeyLookupWithProject that also returns the key's
// row id, so a request can be traced to the key that authenticated it without
// ever carrying the key or its hash, and the environment the key is bound to.
type DBKeyLookupIdentity func(
	ctx context.Context, keySHA256 string,
) (keyID, projectID int64, scope, environment string, found bool, err error)

// KeyIdentity names the key that authenticated a request. ID is the api_keys
// row id, and 0 for the static environment key and for setup keys, which have
// no row at check time.
type KeyIdentity struct {
	ID        int64
	ProjectID int64
	Scope     string
	// Environment is the one the key is bound to, "" for none. It overrides
	// the environment a payload names.
	Environment string
}

// DBKeyTouch is called after a successful DB-based auth to update last_used_at.
type DBKeyTouch func(ctx context.Context, keySHA256 string) error

// SetupKeyVerifier is called when normal auth fails. It checks whether the
// provided raw key is a valid deterministic setup key and, if so, lazily
// provisions the project and API key. Returns (projectID, true, nil) on success.
// err reports a check that could not be answered, which says nothing about the key.
type SetupKeyVerifier func(ctx context.Context, rawKey, projectSlug string) (projectID int64, ok bool, err error)

type Authorizer struct {
	apiKeyHash    []byte
	dbLookup      DBKeyLookupIdentity
	dbTouch       DBKeyTouch
	setupVerifier SetupKeyVerifier
}

func New(apiKey string) *Authorizer {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return &Authorizer{}
	}
	sum := sha256.Sum256([]byte(apiKey))
	return &Authorizer{apiKeyHash: sum[:]}
}

func NewHashed(apiKeySHA256 string) (*Authorizer, error) {
	apiKeySHA256 = strings.TrimSpace(apiKeySHA256)
	if apiKeySHA256 == "" {
		return &Authorizer{}, nil
	}
	decoded, err := hex.DecodeString(apiKeySHA256)
	if err != nil {
		return nil, err
	}
	if len(decoded) != sha256.Size {
		return nil, errors.New("api key hash must be a sha256 hex digest")
	}
	return &Authorizer{apiKeyHash: decoded}, nil
}

// WithDBLookup returns a copy of the Authorizer that will also accept API keys
// found in the database. The lookup and touch functions are called per-request.
func (a *Authorizer) WithDBLookup(lookup DBKeyLookupWithProject, touch DBKeyTouch) *Authorizer {
	if lookup == nil {
		return a.WithDBIdentityLookup(nil, touch)
	}
	return a.WithDBIdentityLookup(func(ctx context.Context, keySHA256 string) (int64, int64, string, string, bool, error) {
		pid, scope, found, err := lookup(ctx, keySHA256)
		return 0, pid, scope, "", found, err
	}, touch)
}

// WithDBIdentityLookup is WithDBLookup for a lookup that also returns the key's
// row id, which request tracing records as the caller.
func (a *Authorizer) WithDBIdentityLookup(lookup DBKeyLookupIdentity, touch DBKeyTouch) *Authorizer {
	if a == nil {
		return &Authorizer{dbLookup: lookup, dbTouch: touch}
	}
	return &Authorizer{apiKeyHash: a.apiKeyHash, dbLookup: lookup, dbTouch: touch, setupVerifier: a.setupVerifier}
}

// WithSetupKeyVerifier returns a copy of the Authorizer that will try setup key
// verification as a last resort when normal auth fails.
func (a *Authorizer) WithSetupKeyVerifier(v SetupKeyVerifier) *Authorizer {
	if a == nil {
		return &Authorizer{setupVerifier: v}
	}
	return &Authorizer{apiKeyHash: a.apiKeyHash, dbLookup: a.dbLookup, dbTouch: a.dbTouch, setupVerifier: v}
}

// Enabled returns true when at least one auth mechanism is configured.
func (a *Authorizer) Enabled() bool {
	if a == nil {
		return false
	}
	return len(a.apiKeyHash) == sha256.Size || a.dbLookup != nil
}

func (a *Authorizer) Valid(provided string) bool {
	return a.ValidWithContext(context.Background(), provided)
}

// ValidWithProject checks the provided key and returns the associated project ID and scope.
// For env-var static keys, projectID=0 and scope="full" are returned (global/admin access).
// Returns (projectID, scope, true) on success, (0, "", false) on failure.
func (a *Authorizer) ValidWithProject(ctx context.Context, provided string) (projectID int64, scope string, ok bool) {
	return a.resolveKey(ctx, provided, true)
}

// ProjectForKey is ValidWithProject without the last-used touch, for callers
// that have already validated the key on this request and only need to know
// which project it is scoped to. Skipping the touch keeps a second write
// attempt off the ingest path — on a read-only reader store that UPDATE is a
// guaranteed failure and logs a warning for every request.
func (a *Authorizer) ProjectForKey(ctx context.Context, provided string) (projectID int64, scope string, ok bool) {
	return a.resolveKey(ctx, provided, false)
}

// ProjectForKeyErr is ProjectForKey that also reports a failed store lookup: err
// wraps ErrKeyLookup and ok is false, so a caller can retry instead of treating
// the key as unbound.
func (a *Authorizer) ProjectForKeyErr(ctx context.Context, provided string) (projectID int64, scope string, ok bool, err error) {
	return a.resolveKeyErr(ctx, provided, false)
}

// IdentityForKeyErr is ProjectForKeyErr that returns everything known about the
// key, its environment included.
func (a *Authorizer) IdentityForKeyErr(ctx context.Context, provided string) (KeyIdentity, bool, error) {
	return a.resolveIdentity(ctx, provided, false)
}

// ErrKeyLookup marks a key check that could not be answered because the key
// store failed (busy database, timeout). It says nothing about the key, so
// callers answer a retryable status, never 401.
var ErrKeyLookup = errors.New("api key lookup failed")

func (a *Authorizer) resolveKey(ctx context.Context, provided string, touch bool) (projectID int64, scope string, ok bool) {
	projectID, scope, ok, _ = a.resolveKeyErr(ctx, provided, touch)
	return projectID, scope, ok
}

// resolveKeyErr is resolveKey that also reports a failed store lookup: err wraps
// ErrKeyLookup and ok is false. A key that is simply not found has a nil err.
func (a *Authorizer) resolveKeyErr(
	ctx context.Context, provided string, touch bool,
) (projectID int64, scope string, ok bool, err error) {
	id, ok, err := a.resolveIdentity(ctx, provided, touch)
	return id.ProjectID, id.Scope, ok, err
}

// resolveIdentity is resolveKeyErr that also names the key by its row id.
func (a *Authorizer) resolveIdentity(
	ctx context.Context, provided string, touch bool,
) (id KeyIdentity, ok bool, err error) {
	if a == nil || !a.Enabled() {
		return KeyIdentity{Scope: "full"}, true, nil
	}

	provided = strings.TrimSpace(provided)
	if provided == "" {
		return KeyIdentity{}, false, nil
	}
	sum := sha256.Sum256([]byte(provided))
	hexSum := hex.EncodeToString(sum[:])

	// Check static env-var hash first (global access, no project binding).
	if len(a.apiKeyHash) == sha256.Size {
		if subtle.ConstantTimeCompare(sum[:], a.apiKeyHash) == 1 {
			return KeyIdentity{Scope: "full"}, true, nil
		}
	}

	return a.lookupStoredKey(ctx, hexSum, touch)
}

// lookupStoredKey checks the DB-stored keys for hexSum. A failed lookup returns
// an error wrapping ErrKeyLookup; a key that is not found has a nil err.
func (a *Authorizer) lookupStoredKey(
	ctx context.Context, hexSum string, touch bool,
) (id KeyIdentity, ok bool, err error) {
	if a.dbLookup == nil {
		return KeyIdentity{}, false, nil
	}
	keyID, pid, sc, env, found, lookupErr := a.dbLookup(ctx, hexSum)
	if lookupErr != nil {
		return KeyIdentity{}, false, errors.Join(ErrKeyLookup, lookupErr)
	}
	if !found {
		return KeyIdentity{}, false, nil
	}
	if touch && a.dbTouch != nil {
		if touchErr := a.dbTouch(ctx, hexSum); touchErr != nil {
			slog.WarnContext(ctx, "auth: failed to update api key last-used timestamp", "project_id", pid, "error", touchErr)
		}
	}
	return KeyIdentity{ID: keyID, ProjectID: pid, Scope: sc, Environment: env}, true, nil
}

// ValidWithSetupFallback is like ValidWithProject but also tries setup key
// verification using the project slug when normal auth fails.
func (a *Authorizer) ValidWithSetupFallback(
	ctx context.Context, provided, projectSlug string,
) (projectID int64, scope string, ok bool) {
	projectID, scope, ok, _ = a.CheckWithSetupFallback(ctx, provided, projectSlug)
	return projectID, scope, ok
}

// CheckWithSetupFallback is ValidWithSetupFallback that tells a rejected key from
// a key check that failed: when the key store errors, ok is false and err wraps
// ErrKeyLookup. The setup fallback is skipped then, since it would write to the
// same failing store.
func (a *Authorizer) CheckWithSetupFallback(
	ctx context.Context, provided, projectSlug string,
) (projectID int64, scope string, ok bool, err error) {
	id, ok, err := a.CheckIdentity(ctx, provided, projectSlug)
	return id.ProjectID, id.Scope, ok, err
}

// CheckIdentity is CheckWithSetupFallback that also names the key that matched.
func (a *Authorizer) CheckIdentity(
	ctx context.Context, provided, projectSlug string,
) (id KeyIdentity, ok bool, err error) {
	id, valid, err := a.resolveIdentity(ctx, provided, true)
	if valid {
		return id, true, nil
	}
	if err != nil {
		return KeyIdentity{}, false, err
	}
	if a.setupVerifier != nil && projectSlug != "" {
		setupPID, setupOK, setupErr := a.setupVerifier(ctx, strings.TrimSpace(provided), projectSlug)
		if setupErr != nil {
			return KeyIdentity{}, false, errors.Join(ErrKeyLookup, setupErr)
		}
		if setupOK {
			return KeyIdentity{ProjectID: setupPID, Scope: "ingest"}, true, nil
		}
	}
	return KeyIdentity{}, false, nil
}

// ValidWithContext checks the provided key against the env-var hash first, then
// the DB lookup if configured. It also calls the touch function on DB hits.
func (a *Authorizer) ValidWithContext(ctx context.Context, provided string) bool {
	_, _, ok := a.ValidWithProject(ctx, provided)
	return ok
}

type UserAuthenticator struct {
	username     string
	passwordHash []byte
	// smoke is the optional second login for the post-deploy browser smoke
	// (see smoke_login.go). Its zero value means disabled.
	smoke login
}

func NewUserAuthenticator(username, password, passwordBcrypt string) (*UserAuthenticator, error) {
	username = strings.TrimSpace(username)
	passwordBcrypt = strings.TrimSpace(passwordBcrypt)
	if username == "" || (password == "" && passwordBcrypt == "") {
		return &UserAuthenticator{}, nil
	}
	if passwordBcrypt != "" {
		if _, err := bcrypt.Cost([]byte(passwordBcrypt)); err != nil {
			return nil, errors.New("BUGBARN_ADMIN_PASSWORD_BCRYPT is not a bcrypt hash")
		}
		return &UserAuthenticator{username: username, passwordHash: []byte(passwordBcrypt)}, nil
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	return &UserAuthenticator{username: username, passwordHash: hash}, nil
}

func (a *UserAuthenticator) Enabled() bool {
	return a != nil && a.username != "" && len(a.passwordHash) > 0
}

func (a *UserAuthenticator) Valid(username, password string) bool {
	_, ok := a.Authenticate(username, password)
	return ok
}

func (a *UserAuthenticator) Username() string {
	if a == nil {
		return ""
	}
	return a.username
}

// SessionManager holds the shared session secret and TTL. Sessions themselves
// are server-side rows (see internal/sessionstore) keyed by an opaque cookie
// handle; this type keys the derived CSRF tokens and carries the absolute
// session lifetime.
type SessionManager struct {
	secret []byte
	ttl    time.Duration
}

func NewSessionManager(secret string, ttl time.Duration) *SessionManager {
	if ttl <= 0 {
		ttl = 12 * time.Hour
	}
	secret = strings.TrimSpace(secret)
	if secret == "" {
		secret = randomSecret()
	}
	return &SessionManager{
		secret: []byte(secret),
		ttl:    ttl,
	}
}

// TTL returns the absolute session lifetime (the hard cap; day-to-day
// session validity is bound to the much shorter IdP access token).
func (m *SessionManager) TTL() time.Duration {
	if m == nil {
		return 12 * time.Hour
	}
	return m.ttl
}

// NewSessionHandle returns a fresh opaque session handle for the browser
// cookie. It carries no claims — the server-side web_sessions row (keyed by
// the handle's SHA-256) is the source of truth.
func NewSessionHandle() string {
	return randomSecret()
}

// HashSessionHandle derives the web_sessions primary key from a cookie value,
// so a database leak never exposes usable session handles.
func HashSessionHandle(handle string) string {
	sum := sha256.Sum256([]byte(handle))
	return hex.EncodeToString(sum[:])
}

func SessionCookie(token string, expires time.Time, secure bool) *http.Cookie {
	return &http.Cookie{
		Name:     "bugbarn_session",
		Value:    token,
		Path:     "/",
		Expires:  expires,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   secure,
		// Secure: true  // enable this behind TLS; leave off for localhost dev
	}
}

func ClearSessionCookie(secure bool) *http.Cookie {
	return &http.Cookie{
		Name:     "bugbarn_session",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   secure,
	}
}

// CSRFToken derives a CSRF token bound to the session secret using HMAC-SHA256.
// The result is the first 16 bytes of the HMAC, hex-encoded (32 chars).
func (m *SessionManager) CSRFToken(sessionToken string) string {
	mac := hmac.New(sha256.New, m.secret)
	mac.Write([]byte(sessionToken))
	sum := mac.Sum(nil)
	return hex.EncodeToString(sum[:16])
}

// CSRFCookie returns the companion CSRF cookie for a session token.
// HttpOnly=false so JavaScript can read and attach it as X-BugBarn-CSRF.
// SameSite=Strict matches the session cookie: this is a same-origin double-submit
// token that is never needed on a cross-site navigation.
func (m *SessionManager) CSRFCookie(sessionToken string, expires time.Time, secure bool) *http.Cookie {
	return &http.Cookie{
		Name:     "bugbarn_csrf",
		Value:    m.CSRFToken(sessionToken),
		Path:     "/",
		Expires:  expires,
		HttpOnly: false,
		SameSite: http.SameSiteStrictMode,
		Secure:   secure,
	}
}

// ClearCSRFCookie clears the CSRF cookie on logout.
func ClearCSRFCookie(secure bool) *http.Cookie {
	return &http.Cookie{
		Name:     "bugbarn_csrf",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: false,
		SameSite: http.SameSiteStrictMode,
		Secure:   secure,
	}
}

func randomSecret() string {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		// crypto/rand failing is catastrophic and unrecoverable. Fail closed
		// rather than fall back to a predictable value (a timestamp) that would
		// let an attacker forge session tokens / nonces.
		panic("auth: crypto/rand unavailable: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(raw[:])
}
