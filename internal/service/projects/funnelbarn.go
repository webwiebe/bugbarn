package projects

import (
	"context"
	"net/url"
	"strings"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
)

// maxFunnelBarnURLLen bounds the stored link.
const maxFunnelBarnURLLen = 2048

// UpdateFunnelBarnURL sets the FunnelBarn page a project's By surface rows link
// to. Empty clears it. The value must be an absolute http or https URL without
// credentials; "{surface}" in it is substituted per row by the UI.
func (s *Service) UpdateFunnelBarnURL(ctx context.Context, slug, raw string) (string, error) {
	link := strings.TrimSpace(raw)
	if link != "" {
		if err := validateFunnelBarnURL(link); err != nil {
			return "", err
		}
	}
	c := call{span: "UpdateFunnelBarnURL", msg: "update project funnelbarn url", attrs: slugAttr(slug), args: []any{"slug", slug}}
	return traced(ctx, s, c, func(ctx context.Context) (string, error) {
		if err := s.policy.UpdateProjectFunnelBarnURL(ctx, slug, link); err != nil {
			return "", err
		}
		s.logger.InfoContext(ctx, "project funnelbarn url updated", "slug", slug, "set", link != "")
		return link, nil
	})
}

func validateFunnelBarnURL(link string) error {
	if len(link) > maxFunnelBarnURLLen {
		return apperr.InvalidInput("funnelbarn_url is too long", nil)
	}
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return apperr.InvalidInput("funnelbarn_url must be an absolute http or https URL without credentials", nil)
	}
	return nil
}
