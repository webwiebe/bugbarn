package config

import "testing"

func TestLoadReadsOIDCOrganizationID(t *testing.T) {
	t.Setenv("BUGBARN_OIDC_ORGANIZATION_ID", "org-home")
	if got := load(t).OIDC.OrganizationID; got != "org-home" {
		t.Errorf("OIDCOrganizationID = %q", got)
	}
}
