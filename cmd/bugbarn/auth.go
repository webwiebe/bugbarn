package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"log/slog"
	"sync"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/keytouch"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
)

// batchedKeyTouch gives the process that owns the write connection the same
// coalescing the readers use: a request records the key use in memory and one
// transaction per keytouch.FlushInterval writes it. One UPDATE per request kept
// the single write connection busy about 3 times a second in production
// (webwiebe/bugbarn#300). The final flush runs when ctx ends; wg tracks it.
func batchedKeyTouch(ctx context.Context, store *storage.Store, wg *sync.WaitGroup, logger *slog.Logger) auth.DBKeyTouch {
	b := keytouch.NewBatcher(store.TouchAPIKeysAt, logger)
	wg.Add(1)
	go func() {
		defer wg.Done()
		b.Run(ctx)
	}()
	return b.Touch
}

func buildOIDCClient(cfg config.Config, logger *slog.Logger) *auth.OIDCClient {
	oc := auth.OIDCConfig{
		Issuer:                 cfg.OIDC.Issuer,
		ClientID:               cfg.OIDC.ClientID,
		ClientSecret:           cfg.OIDC.ClientSecret,
		RedirectURL:            cfg.OIDC.RedirectURL,
		RequiredOrganizationID: cfg.OIDC.OrganizationID,
	}
	if !oc.Enabled() {
		return nil
	}
	logger.Info("oidc: enabled", "issuer", oc.Issuer, "client_id", oc.ClientID,
		"required_organization_id", oc.RequiredOrganizationID)
	if oc.RequiredOrganizationID == "" {
		logger.Error("oidc: BUGBARN_OIDC_ORGANIZATION_ID is not set, every OIDC sign-in will be refused")
	}
	return auth.NewOIDCClient(oc)
}

// newAPIAuthorizer builds the ingest authorizer. touch records a key's last
// use: the store itself where it can write, the reader's batcher where it cannot.
//
// The result always has the database key store, so it is always Enabled and
// never fails open: auth.Authorizer accepts every key when it has no mechanism
// at all, and a startup guard against that once sat in run and runReader but
// could never fire. TestNewAPIAuthorizerIsAlwaysEnabled holds the invariant.
func newAPIAuthorizer(cfg config.Config, store *storage.Store, touch auth.DBKeyTouch) (*auth.Authorizer, error) {
	var base *auth.Authorizer
	var err error
	if cfg.APIKeySHA256 != "" {
		base, err = auth.NewHashed(cfg.APIKeySHA256)
		if err != nil {
			return nil, err
		}
	} else {
		base = auth.New(cfg.APIKey)
	}
	base = base.WithDBIdentityLookup(store.LookupAPIKeySHA256, touch)
	if cfg.SessionSecret != "" {
		verifier := withSetupKeyRevocation(newSetupKeyVerifier(cfg.SessionSecret), store.SetupKeyRevoked)
		base = base.WithSetupKeyVerifier(withSetupKeyUsage(verifier, slog.Default()))
	}
	return base, nil
}

// newSetupKeyVerifier returns a verifier that authorizes a setup key purely by
// its HMAC — it performs no database writes, so it is safe on the read-only
// reader pods that serve public ingest (CQRS split). The project is created
// (pending, awaiting approval) lazily on the writer when the forwarded event is
// consumed; see ingestproc.Processor.EnsureProjectForIngest. ProjectID is 0
// because the reader resolves projects by slug downstream, not at auth time.
func newSetupKeyVerifier(secret string) auth.SetupKeyVerifier {
	return func(_ context.Context, rawKey, projectSlug string) (int64, bool, error) {
		expected := setupKey(secret, projectSlug)
		if expected == "" || subtle.ConstantTimeCompare([]byte(rawKey), []byte(expected)) != 1 {
			return 0, false, nil
		}
		return 0, true, nil
	}
}

func setupKey(secret, slug string) string {
	if secret == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("setup:" + slug))
	return hex.EncodeToString(mac.Sum(nil))[:40]
}

// runWorkerOnce replays queued records into the persistent store for local maintenance.
