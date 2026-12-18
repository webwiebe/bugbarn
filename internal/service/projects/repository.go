package projects

import (
	"context"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// Repository is everything the service reads and writes. It composes one
// small interface per area, and the Service keeps each area behind its own
// field, so a method (and a test fake) names only the area it touches.
// *storage.Store satisfies all of them.
type Repository interface {
	ProjectStore
	PolicyStore
	AliasStore
	GroupStore
	APIKeyStore
	SettingsStore
}

// ProjectStore holds the lifecycle of a project: create, approve, find,
// rename, merge, archive and delete.
type ProjectStore interface {
	ListProjects(context.Context) ([]domain.Project, error)
	CreateProject(ctx context.Context, name, slug string) (domain.Project, error)
	EnsureProject(ctx context.Context, slug string) (domain.Project, error)
	EnsureProjectPending(ctx context.Context, slug string) (domain.Project, error)
	ApproveProject(ctx context.Context, slug string) error
	DeleteProject(ctx context.Context, slug string) error
	ProjectBySlug(ctx context.Context, slug string) (domain.Project, error)
	DefaultProjectID() int64

	RenameProject(ctx context.Context, oldSlug, newSlug, newName string) error
	MergeProjects(ctx context.Context, sourceSlug, targetSlug string) error
	MergeProjectsAs(ctx context.Context, sourceSlug, targetSlug, environment string) error
	MergeProjectsReport(ctx context.Context, sourceSlug, targetSlug, environment string, dryRun bool) (domain.MergeReport, error)
	ArchiveProject(ctx context.Context, slug string, quietFor time.Duration) (time.Time, error)
	UnarchiveProject(ctx context.Context, slug string) error
}

// PolicyStore holds the per-project settings and the usage counts shown next
// to them.
type PolicyStore interface {
	// Volume policy: retention window and event sampling.
	UpdateProjectLimits(ctx context.Context, slug string, retentionDays *int, sampling string) error
	SampleAfter() int64

	// FunnelBarn link shown next to the By surface table.
	UpdateProjectFunnelBarnURL(ctx context.Context, slug, url string) error

	// Silence rules opt-out (bugbarn#252): empty = watched, "off" = skipped.
	UpdateProjectSilenceWatch(ctx context.Context, slug, value string) error
	ProjectSilenceWatch(ctx context.Context, slug string) (string, error)

	ProjectUsageAll(ctx context.Context) (map[int64]domain.ProjectUsage, error)
}

// AliasStore holds the alternative slugs that resolve to a project.
type AliasStore interface {
	CreateAlias(ctx context.Context, aliasSlug string, projectID int64) error
	DeleteAlias(ctx context.Context, aliasSlug string) error
	ResolveAlias(ctx context.Context, slug string) (int64, error)
	ListAliases(ctx context.Context) ([]domain.ProjectAlias, error)
}

// GroupStore holds project groups and their membership.
type GroupStore interface {
	CreateGroup(ctx context.Context, name, slug string) (domain.ProjectGroup, error)
	ListGroups(context.Context) ([]domain.ProjectGroup, error)
	DeleteGroup(ctx context.Context, slug string) error
	AssignProjectToGroup(ctx context.Context, projectSlug, groupSlug string) error
	RemoveProjectFromGroup(ctx context.Context, projectSlug string) error
	ListGroupProjects(ctx context.Context, groupSlug string) ([]domain.Project, error)
}

// APIKeyStore holds API keys and the setup keys' revocations.
type APIKeyStore interface {
	ListAPIKeys(context.Context) ([]domain.APIKey, error)
	CreateAPIKey(ctx context.Context, name string, projectID int64, keySHA256, scope string) (domain.APIKey, error)
	DeleteAPIKey(ctx context.Context, id int64) error
	EnsureSetupAPIKey(ctx context.Context, name string, projectID int64, keySHA256 string) error
	ValidAPIKeySHA256(ctx context.Context, keySHA256 string) (projectID int64, scope string, found bool, err error)
	TouchAPIKey(ctx context.Context, keySHA256 string) error
	APIKeyByID(ctx context.Context, id int64) (domain.APIKey, error)
	SetAPIKeyEnvironment(ctx context.Context, id int64, environment string) error
	SetAPIKeyHint(ctx context.Context, id int64, hint string) error
	APIKeyHints(ctx context.Context) (map[int64]string, error)
	RevokeSetupKey(ctx context.Context, slug, keySHA256 string) error
	ListSetupKeyRevocations(ctx context.Context) ([]domain.SetupKeyRevocation, error)
}

// SettingsStore holds the instance-wide key/value settings.
type SettingsStore interface {
	GetSettings(context.Context) (map[string]string, error)
	UpdateSettings(context.Context, map[string]string) error
}
