package main

import (
	"errors"
	"net/http"
	"os"
	"time"

	bb "github.com/wiebe-xyz/bugbarn-go"
)

func initTelemetry(cfg Config) {
	if cfg.Telemetry != nil && !*cfg.Telemetry {
		return
	}
	endpoint := cfg.URL
	if endpoint == "" {
		return
	}
	var apiKey string
	if cfg.Auth.Type == "apikey" {
		apiKey = cfg.Auth.APIKey
	}
	if apiKey == "" {
		return
	}
	bb.Init(bb.Options{
		APIKey:      apiKey,
		Endpoint:    endpoint,
		ProjectSlug: "bb-cli",
		Release:     Version,
		Environment: telemetryEnvironment(),
	})
}

// telemetryEnvironment is BUGBARN_ENVIRONMENT when set. Without it a released
// binary reports as production and a local build as dev.
func telemetryEnvironment() string {
	if env := os.Getenv("BUGBARN_ENVIRONMENT"); env != "" {
		return env
	}
	if Version == "dev" {
		return "dev"
	}
	return "production"
}

func shutdownTelemetry() {
	bb.Shutdown(2 * time.Second)
}

// faultError marks an error that points at a bug in BugBarn or in bb itself.
// Only these are reported. A mistyped command, an unknown project, a 4xx answer
// or a key request nobody approved is not marked.
type faultError struct{ err error }

func (f faultError) Error() string { return f.err.Error() }
func (f faultError) Unwrap() error { return f.err }

func fault(err error) error { return faultError{err} }

// statusError marks err as a fault when the server answered 5xx.
func statusError(status int, err error) error {
	if status >= http.StatusInternalServerError {
		return fault(err)
	}
	return err
}

// captureError is replaced in tests.
var captureError = func(err error) { bb.CaptureError(err) }

func reportError(err error) {
	var f faultError
	if !errors.As(err, &f) {
		return
	}
	// Report the error itself, so the issue keeps the type of its cause.
	if direct, ok := err.(faultError); ok {
		err = direct.err
	}
	captureError(err)
}
