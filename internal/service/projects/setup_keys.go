package projects

import (
	"context"

	"go.opentelemetry.io/otel/attribute"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// APIKey returns one API key row, without the plaintext key.
func (s *Service) APIKey(ctx context.Context, id int64) (domain.APIKey, error) {
	c := call{span: "APIKey", msg: "get api key", args: []any{"api_key_id", id},
		attrs: []attribute.KeyValue{attribute.Int64("api_key_id", id)}}
	return traced(ctx, s, c, func(ctx context.Context) (domain.APIKey, error) { return s.repo.APIKeyByID(ctx, id) })
}

// RevokeSetupKey ends the derived setup key of slug for good. keySHA256 is that
// key's hash, so its row goes in the same step when there is one.
func (s *Service) RevokeSetupKey(ctx context.Context, slug, keySHA256 string) error {
	c := call{span: "RevokeSetupKey", msg: "revoke setup key", args: []any{"slug", slug}}
	return tracedDo(ctx, s, c, func(ctx context.Context) error {
		if err := s.repo.RevokeSetupKey(ctx, slug, keySHA256); err != nil {
			return err
		}
		s.logger.InfoContext(ctx, "setup key revoked", "slug", slug)
		return nil
	})
}

// ListSetupKeyRevocations returns every revoked setup key.
func (s *Service) ListSetupKeyRevocations(ctx context.Context) ([]domain.SetupKeyRevocation, error) {
	return traced(ctx, s, call{span: "ListSetupKeyRevocations", msg: "list setup key revocations"},
		func(ctx context.Context) ([]domain.SetupKeyRevocation, error) {
			return s.repo.ListSetupKeyRevocations(ctx)
		})
}
