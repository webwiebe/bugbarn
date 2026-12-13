package api

import (
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/sessionstore"
)

// The OIDC client and the session store are set by two separate setters, and the
// server wiring runs them in a different order on the writer and the reader. A
// Direct store must end up refreshing through the server's client either way.
func TestSessionRefresherWiringIgnoresSetterOrder(t *testing.T) {
	cfg := auth.OIDCConfig{Issuer: "https://idp.example.com", ClientID: "bugbarn", RedirectURL: "http://bugbarn.example.com/cb"}

	cases := []struct {
		name  string
		wire  func(s *Server, direct *sessionstore.Direct, oidc *auth.OIDCClient)
		oidcN int // how many times the client is set, to show repeats change nothing
	}{
		{"client then store", func(s *Server, d *sessionstore.Direct, c *auth.OIDCClient) {
			s.SetOIDCClient(c)
			s.SetSessionStore(d)
		}, 1},
		{"store then client", func(s *Server, d *sessionstore.Direct, c *auth.OIDCClient) {
			s.SetSessionStore(d)
			s.SetOIDCClient(c)
		}, 1},
		{"repeated, interleaved", func(s *Server, d *sessionstore.Direct, c *auth.OIDCClient) {
			s.SetOIDCClient(c)
			s.SetSessionStore(d)
			s.SetOIDCClient(c)
			s.SetSessionStore(d)
		}, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := mustOpenStore(t)
			t.Cleanup(func() { store.Close() })
			s := NewServer(nil, store, nil)
			direct := sessionstore.NewDirect(store, nil)
			client := auth.NewOIDCClient(cfg)

			tc.wire(s, direct, client)

			if s.oidc != client || s.sessionStore != sessionstore.Store(direct) {
				t.Fatalf("setters did not store their argument: oidc=%v store=%v", s.oidc, s.sessionStore)
			}
			if got := direct.Refresher(); got != sessionstore.TokenRefresher(client) {
				t.Fatalf("direct store refresher = %v, want the server's OIDC client", got)
			}
		})
	}
}

// Without an OIDC client the store keeps the refresher it had, and a Remote
// store, which refreshes on the writer, is left alone.
func TestSessionRefresherWiringWithoutClient(t *testing.T) {
	store := mustOpenStore(t)
	t.Cleanup(func() { store.Close() })
	s := NewServer(nil, store, nil)
	direct := sessionstore.NewDirect(store, nil)
	s.SetSessionStore(direct)
	if direct.Refresher() != nil {
		t.Fatalf("refresher = %v with no OIDC client set", direct.Refresher())
	}

	s.SetSessionStore(sessionstore.NewRemote(store, "http://writer.invalid", "secret"))
	s.SetOIDCClient(auth.NewOIDCClient(auth.OIDCConfig{Issuer: "https://idp.example.com", ClientID: "bugbarn"}))
	if direct.Refresher() != nil {
		t.Fatalf("a replaced store was wired: %v", direct.Refresher())
	}
}
