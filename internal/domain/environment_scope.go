package domain

import "context"

// AttributeEnvironmentFacetKey is the issue facet that holds the environment
// attribute SDKs send; the dashboard filters on it.
const AttributeEnvironmentFacetKey = "attributes.environment"

type environmentKey struct{}

// WithEnvironment narrows the reads that honor it (the issue status counts) to
// one environment. An empty name means every environment.
func WithEnvironment(ctx context.Context, environment string) context.Context {
	return context.WithValue(ctx, environmentKey{}, environment)
}

// EnvironmentFromContext returns the environment set by WithEnvironment.
func EnvironmentFromContext(ctx context.Context) string {
	environment, _ := ctx.Value(environmentKey{}).(string)
	return environment
}
