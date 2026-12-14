package api

import (
	"net"
	"strings"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/sessionstore"
)

// The setters of authState: how callers prove who they are.

// SetOIDCClient wires the optional iambarn OIDC login adapter. When set, the
// frontend's runtime-config reports oidc.enabled=true and the SPA redirects to
// /api/v1/oidc/login on the login screen. Local single-user login still works.
func (s *Server) SetOIDCClient(c *auth.OIDCClient) {
	s.oidc = c
	s.wireSessionRefresher()
}

// SetSessionStore overrides the session store (reader mode wires the Remote
// implementation pointing at the writer's internal endpoints).
func (s *Server) SetSessionStore(store sessionstore.Store) {
	s.sessionStore = store
	s.wireSessionRefresher()
}

// wireSessionRefresher points a Direct session store at the OIDC client, so it
// refreshes tokens through the same client the login flow uses. Both setters end
// here, which makes the wiring independent of the order they run in: whichever
// of the two comes last finds the other already set. A Remote store refreshes
// on the writer and needs nothing. Safe to call any number of times.
func (s *Server) wireSessionRefresher() {
	if s.oidc == nil {
		return
	}
	if direct, ok := s.sessionStore.(*sessionstore.Direct); ok && direct != nil {
		direct.SetRefresher(s.oidc)
	}
}

// SetAuthEnvironment records the deployment environment ("production",
// "staging", "testing", or "" for local dev) so cookie/security defaults can
// fail closed outside dev.
func (s *Server) SetAuthEnvironment(env string) {
	s.environment = strings.TrimSpace(env)
}

// SetOIDCRefreshGrace bounds how long sessions are served on stale tokens
// during an IdP outage. Zero keeps the 1h default.
func (s *Server) SetOIDCRefreshGrace(d time.Duration) {
	if d > 0 {
		s.oidcRefreshGrace = d
	}
}

// SetInternalSessionSecret enables the writer-internal session endpoints,
// authenticated by an HMAC over the request body with this shared secret.
// Writer/single-process only.
func (s *Server) SetInternalSessionSecret(secret string) {
	secret = strings.TrimSpace(secret)
	if secret != "" {
		s.internalSessionSecret = []byte(secret)
	}
}

// SetTrustedProxies sets the CIDRs from which X-Forwarded-For, -Host and -Proto are trusted.
func (s *Server) SetTrustedProxies(cidrs []*net.IPNet) {
	s.trustedProxies = cidrs
	s.ingestHandler.SetClientIP(s.clientIP)
}
