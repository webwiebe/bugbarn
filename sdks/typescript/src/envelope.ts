import { getBreadcrumbs } from "./breadcrumbs.js";
import { normalizeError, parseStacktrace } from "./stacktrace.js";
import type { BugBarnEnvelope, CaptureOptions } from "./types.js";
import { getUser } from "./user.js";

const SDK_NAME = "bugbarn.typescript";
export const SDK_VERSION = "1.2.0";

/** The settings of the client that every envelope carries. */
export interface EnvelopeDefaults {
  release?: string;
  dist?: string;
  environment?: string;
}

/**
 * Adds the configured environment unless the caller already set one for this
 * event. `environment` is what the dashboard filters and fingerprints on;
 * `deployment.environment` is the OpenTelemetry key the server turns into the
 * environment facet.
 */
function withEnvironment(
  attributes: Record<string, unknown> | undefined,
  environment: string | undefined,
): Record<string, unknown> | undefined {
  if (!environment) {
    return attributes;
  }
  const merged: Record<string, unknown> = { ...attributes };
  if (!("environment" in merged)) {
    merged.environment = environment;
  }
  if (!("deployment.environment" in merged)) {
    merged["deployment.environment"] = merged.environment;
  }
  return merged;
}

/**
 * Adds the release as attributes.release, the key the server reads for the
 * release facet, unless the caller set one for this event. The top-level
 * `release` on the envelope stays for source map lookup.
 */
function withRelease(
  attributes: Record<string, unknown> | undefined,
  release: string | undefined,
): Record<string, unknown> | undefined {
  if (!release || (attributes && "release" in attributes)) {
    return attributes;
  }
  return { ...attributes, release };
}

export function buildEnvelope(error: unknown, defaults: EnvelopeDefaults, options?: CaptureOptions): BugBarnEnvelope {
  const normalized = normalizeError(error);
  const crumbs = getBreadcrumbs();
  const release = options?.release ?? defaults.release;
  return {
    timestamp: new Date().toISOString(),
    severityText: "ERROR",
    body: normalized.message,
    release,
    dist: options?.dist ?? defaults.dist,
    exception: {
      type: normalized.name || "Error",
      message: normalized.message,
      stacktrace: parseStacktrace(normalized.stack),
    },
    attributes: withRelease(withEnvironment(options?.attributes, defaults.environment), release),
    tags: options?.tags,
    extra: options?.extra,
    user: getUser() ?? undefined,
    breadcrumbs: crumbs.length > 0 ? crumbs : undefined,
    sender: {
      sdk: {
        name: SDK_NAME,
        version: SDK_VERSION,
      },
    },
  };
}
