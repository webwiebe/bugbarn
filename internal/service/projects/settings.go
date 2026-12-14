package projects

import (
	"context"
)

func (s *Service) GetSettings(ctx context.Context) (map[string]string, error) {
	return traced(ctx, s, call{span: "GetSettings", msg: "get settings"},
		func(ctx context.Context) (map[string]string, error) { return s.settings.GetSettings(ctx) })
}

func (s *Service) UpdateSettings(ctx context.Context, values map[string]string) error {
	return tracedDo(ctx, s, call{span: "UpdateSettings", msg: "update settings"},
		func(ctx context.Context) error { return s.settings.UpdateSettings(ctx, values) })
}
