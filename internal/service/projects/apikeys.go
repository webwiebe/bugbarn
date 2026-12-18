package projects

import (
	"context"

	"go.opentelemetry.io/otel/attribute"

	"github.com/wiebe-xyz/bugbarn/internal/apperr"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

func (s *Service) ListAPIKeys(ctx context.Context) ([]domain.APIKey, error) {
	return traced(ctx, s, call{span: "ListAPIKeys", msg: "list api keys"},
		func(ctx context.Context) ([]domain.APIKey, error) { return s.keys.ListAPIKeys(ctx) })
}

func (s *Service) CreateAPIKey(ctx context.Context, name string, projectID int64, keySHA256, scope string) (domain.APIKey, error) {
	return traced(ctx, s, call{span: "CreateAPIKey", msg: "create api key", args: []any{"name", name}},
		func(ctx context.Context) (domain.APIKey, error) {
			key, err := s.keys.CreateAPIKey(ctx, name, projectID, keySHA256, scope)
			if err != nil {
				return domain.APIKey{}, err
			}
			s.logger.InfoContext(ctx, "api key created", "name", name, "project_id", projectID)
			return key, nil
		})
}

func (s *Service) DeleteAPIKey(ctx context.Context, id int64) error {
	c := call{span: "DeleteAPIKey", msg: "delete api key", args: []any{"id", id},
		attrs: []attribute.KeyValue{attribute.Int64("api_key_id", id)}}
	return tracedDo(ctx, s, c, func(ctx context.Context) error { return s.keys.DeleteAPIKey(ctx, id) })
}

// SetAPIKeyEnvironment binds a key to an environment, or releases it with "".
func (s *Service) SetAPIKeyEnvironment(ctx context.Context, id int64, environment string) error {
	if !validEnvironmentName(environment) {
		return apperr.InvalidInput("environment must be 1 to 64 letters, digits, dots, underscores or hyphens, or empty", nil)
	}
	c := call{span: "SetAPIKeyEnvironment", msg: "set api key environment", args: []any{"id", id},
		attrs: []attribute.KeyValue{attribute.Int64("api_key_id", id)}}
	return tracedDo(ctx, s, c, func(ctx context.Context) error {
		if err := s.keys.SetAPIKeyEnvironment(ctx, id, environment); err != nil {
			return err
		}
		s.logger.InfoContext(ctx, "api key environment set", "id", id, "environment", environment)
		return nil
	})
}

func (s *Service) EnsureSetupAPIKey(ctx context.Context, name string, projectID int64, keySHA256 string) error {
	return tracedDo(ctx, s, call{span: "EnsureSetupAPIKey", msg: "ensure setup api key"},
		func(ctx context.Context) error { return s.keys.EnsureSetupAPIKey(ctx, name, projectID, keySHA256) })
}

func (s *Service) ValidAPIKeySHA256(ctx context.Context, keySHA256 string) (projectID int64, scope string, found bool, err error) {
	type verdict struct {
		projectID int64
		scope     string
		found     bool
	}
	v, err := traced(ctx, s, call{span: "ValidAPIKeySHA256", msg: "validate api key"},
		func(ctx context.Context) (verdict, error) {
			projectID, scope, found, err := s.keys.ValidAPIKeySHA256(ctx, keySHA256)
			return verdict{projectID, scope, found}, err
		})
	return v.projectID, v.scope, v.found, err
}

func (s *Service) TouchAPIKey(ctx context.Context, keySHA256 string) error {
	return tracedDo(ctx, s, call{span: "TouchAPIKey", msg: "touch api key"},
		func(ctx context.Context) error { return s.keys.TouchAPIKey(ctx, keySHA256) })
}

// SetAPIKeyHint records the short hint shown next to a key. A key works without
// one, so a failure is the caller's to log and ignore.
func (s *Service) SetAPIKeyHint(ctx context.Context, id int64, hint string) error {
	return tracedDo(ctx, s, call{span: "SetAPIKeyHint", msg: "set api key hint", args: []any{"id", id}},
		func(ctx context.Context) error { return s.keys.SetAPIKeyHint(ctx, id, hint) })
}

// APIKeyHints returns the hint of each key that has one, by key id.
func (s *Service) APIKeyHints(ctx context.Context) (map[int64]string, error) {
	return traced(ctx, s, call{span: "APIKeyHints", msg: "list api key hints"},
		func(ctx context.Context) (map[int64]string, error) { return s.keys.APIKeyHints(ctx) })
}
