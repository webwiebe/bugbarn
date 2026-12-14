package config

import "testing"

func TestLoadReadsFrontendTraces(t *testing.T) {
	t.Setenv("BUGBARN_FRONTEND_TRACES_URL", "https://spanbarn.example.com")
	t.Setenv("BUGBARN_FRONTEND_TRACES_API_KEY", "project-key")

	cfg := load(t)
	if cfg.FrontendTraces.URL != "https://spanbarn.example.com" || cfg.FrontendTraces.Key != "project-key" {
		t.Fatalf("frontend traces = %q, %q", cfg.FrontendTraces.URL, cfg.FrontendTraces.Key)
	}
}

func TestFrontendTracesAreOffByDefault(t *testing.T) {
	t.Setenv("BUGBARN_FRONTEND_TRACES_URL", "")
	t.Setenv("BUGBARN_FRONTEND_TRACES_API_KEY", "")

	cfg := load(t)
	if cfg.FrontendTraces.URL != "" || cfg.FrontendTraces.Key != "" {
		t.Fatalf("frontend traces = %q, %q; want both empty", cfg.FrontendTraces.URL, cfg.FrontendTraces.Key)
	}
}
