package api

import (
	"net"
	"testing"
	"time"
)

func TestApplyOptionsSetsEveryField(t *testing.T) {
	store := mustOpenStore(t)
	defer store.Close()
	srv := NewServer(nil, store, nil)
	_, cidr, err := net.ParseCIDR("10.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}

	srv.Apply(Options{
		BuildVersion:          "v9.9.9",
		BuildCommit:           "abc123",
		BuildTime:             "2026-12-13T12:00:00Z",
		SessionSecret:         "secret",
		PublicURL:             "https://bugbarn.example",
		Environment:           " staging ",
		OIDCRefreshGrace:      2 * time.Hour,
		TrustedProxies:        []*net.IPNet{cidr},
		AutoApproveProjects:   true,
		RetentionDays:         45,
		MaxSourceMapBytes:     1 << 20,
		FunnelBarnEndpoint:    "https://funnel.example",
		FunnelBarnAPIKey:      "fb-key",
		BrandTraceSiteKey:     "bt-key",
		FrontendTracesURL:     "https://spans.example/",
		FrontendTracesKey:     "span-key",
		FrontendTracesService: "bugbarn-web",
		SpanBarnUIURL:         "https://spans.example/ui/",
	})

	checks := []struct {
		name string
		ok   bool
	}{
		{"build", srv.build == buildInfo{Version: "v9.9.9", Commit: "abc123", Built: "2026-12-13T12:00:00Z"}},
		{"setup config", srv.sessionSecret == "secret" && srv.publicURL == "https://bugbarn.example"},
		{"environment is trimmed", srv.environment == "staging"},
		{"oidc grace", srv.oidcRefreshGrace == 2*time.Hour},
		{"trusted proxies", len(srv.trustedProxies) == 1},
		{"auto approve", srv.autoApproveProjects},
		{"retention", srv.globalRetentionDays == 45},
		{"source map limit", srv.maxSourceMapBytes == 1<<20},
		{"funnelbarn", srv.funnelBarn.Enabled && srv.funnelBarn.APIKey == "fb-key"},
		{"brandtrace", srv.brandTraceSiteKey == "bt-key"},
		{"frontend traces", srv.frontendTraces != nil},
		{"spanbarn ui url is trimmed", srv.spanBarnUIURL == "https://spans.example/ui"},
	}
	for _, c := range checks {
		if !c.ok {
			t.Errorf("Apply left %s unset", c.name)
		}
	}
}

// A zero Options keeps the defaults the zero-guarded setters protect.
func TestApplyZeroOptionsKeepsDefaults(t *testing.T) {
	store := mustOpenStore(t)
	defer store.Close()
	srv := NewServer(nil, store, nil)
	grace, maxMap := srv.oidcRefreshGrace, srv.maxSourceMapBytes

	srv.Apply(Options{})

	if srv.oidcRefreshGrace != grace {
		t.Errorf("oidcRefreshGrace = %v, want the default %v", srv.oidcRefreshGrace, grace)
	}
	if srv.maxSourceMapBytes != maxMap {
		t.Errorf("maxSourceMapBytes = %d, want the default %d", srv.maxSourceMapBytes, maxMap)
	}
	if srv.trustedProxies != nil {
		t.Errorf("trustedProxies = %v, want none", srv.trustedProxies)
	}
	if srv.frontendTraces != nil || srv.funnelBarn.Enabled {
		t.Errorf("optional integrations should stay off")
	}
}
