package api

// The setters of siteIntegrations: what the runtime-config and setup endpoints
// hand to the dashboard.

// SetSetupConfig wires the session secret and public URL for the setup page.
func (s *Server) SetSetupConfig(sessionSecret, publicURL string) {
	s.sessionSecret = sessionSecret
	s.publicURL = publicURL
}

// SetFunnelBarnConfig wires optional FunnelBarn analytics tracking config.
// If endpoint is empty, the runtime-config endpoint returns enabled=false.
func (s *Server) SetFunnelBarnConfig(endpoint, apiKey string) {
	s.funnelBarn = funnelBarnConfig{}
	if endpoint != "" {
		s.funnelBarn = funnelBarnConfig{Enabled: true, Endpoint: endpoint, APIKey: apiKey}
	}
}

// SetBrandTraceSiteKey wires the public BrandTrace site key. The runtime-config
// endpoint hands it to the dashboard, which loads the BrandTrace SDK only when
// the key is set.
func (s *Server) SetBrandTraceSiteKey(key string) {
	s.brandTraceSiteKey = key
}

// SetSelfReportingConfig exposes the ingest API key to the web frontend so it
// can report its own errors back into BugBarn, under environment. The
// runtime-config endpoint is public, so pass an ingest-scope key only.
func (s *Server) SetSelfReportingConfig(apiKey, project, environment string) {
	s.bugbarnSelf = bugbarnSelfConfig{}
	if apiKey != "" {
		s.bugbarnSelf = bugbarnSelfConfig{Enabled: true, APIKey: apiKey, Project: project, Environment: environment}
	}
}
