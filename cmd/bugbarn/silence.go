package main

import (
	"context"
	"log/slog"
	"sync"

	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/ingestproc"
	"github.com/wiebe-xyz/bugbarn/internal/mailbudget"
	"github.com/wiebe-xyz/bugbarn/internal/silence"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
)

// startSilenceRules starts the revised silence rules (bugbarn#252). Writer-only:
// they read the whole database and, in file mode, persist through the same
// pipeline as SDK events. Dry run is the default and files nothing. Every
// finding also goes into the self-report project's logs, so `bb logs` shows it.
func startSilenceRules(ctx context.Context, cfg config.Config, store *storage.Store, proc *ingestproc.Processor, mails *mailbudget.Budget, wg *sync.WaitGroup, log *slog.Logger) {
	rulesCfg := silence.DefaultRulesConfig()
	rulesCfg.Mode = silence.ParseMode(cfg.Silence.Rules)
	rulesLog := log.With("component", "silence-rules")
	projects := store.Domains().Projects
	rules := silence.NewRules(rulesCfg, silence.StoreSource{ProjectStore: projects}, rulesLog).
		WithShipper(silence.NewLogShipper(store, store, cfg.Self.Project, rulesLog).WithEnvironment(cfg.Environment)).
		WithFiler(silence.NewReporter(store, internalPersist(proc), cfg.Silence.Project, rulesLog))
	if n := stoppedSenderNotifier(cfg, mails); n != nil {
		rules.WithNotifier(n, projects)
	}
	rules.Start(ctx, wg)
}
