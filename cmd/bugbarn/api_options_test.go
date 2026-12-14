package main

import (
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/config"
)

func TestAPIOptionsMapsConfig(t *testing.T) {
	_, cidr, err := net.ParseCIDR("192.168.0.0/16")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{
		SessionSecret:       "s",
		PublicURL:           "https://bb.example",
		Environment:         "production",
		OIDC:                config.OIDC{RefreshGrace: 90 * time.Minute},
		TrustedProxies:      []*net.IPNet{cidr},
		AutoApproveProjects: true,
		EventRetentionDays:  30,
		MaxSourceMapBytes:   123,
		FunnelBarn:          config.FunnelBarn{Endpoint: "fb", APIKey: "fbk"},
		BrandTraceSiteKey:   "btk",
		FrontendTraces:      config.FrontendTraces{URL: "spans", Key: "spk", SpanBarnUIURL: "ui"},
	}

	got := apiOptions(cfg)

	if got.SessionSecret != "s" || got.PublicURL != "https://bb.example" || got.Environment != "production" {
		t.Errorf("setup fields = %q %q %q", got.SessionSecret, got.PublicURL, got.Environment)
	}
	if got.OIDCRefreshGrace != 90*time.Minute || got.RetentionDays != 30 || got.MaxSourceMapBytes != 123 || !got.AutoApproveProjects {
		t.Errorf("limits = %+v", got)
	}
	if !reflect.DeepEqual(got.TrustedProxies, cfg.TrustedProxies) {
		t.Errorf("TrustedProxies = %v", got.TrustedProxies)
	}
	if got.FunnelBarnEndpoint != "fb" || got.FunnelBarnAPIKey != "fbk" || got.BrandTraceSiteKey != "btk" {
		t.Errorf("analytics keys = %+v", got)
	}
	if got.FrontendTracesURL != "spans" || got.FrontendTracesKey != "spk" || got.FrontendTracesService != "bugbarn-web" || got.SpanBarnUIURL != "ui" {
		t.Errorf("frontend traces = %+v", got)
	}
	if got.BuildVersion != Version || got.BuildCommit != Commit || got.BuildTime != BuildTime {
		t.Errorf("build info = %q %q %q", got.BuildVersion, got.BuildCommit, got.BuildTime)
	}
}
