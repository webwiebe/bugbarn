import { Client } from "./client.js";
import { createTransport } from "./transport.js";
import { uploadSourceMap, createSourceMapUploader } from "./source-maps.js";
import type { BugBarnClientOptions, CaptureOptions, CheckInOptions, CheckInStatus } from "./types.js";

const client = new Client();

export function init(options: BugBarnClientOptions): void {
  client.init(options);
}

export function captureException(error: unknown, options?: CaptureOptions): Promise<void> {
  return client.captureException(error, options);
}

/**
 * Reports that a scheduled job ran. If the job stays silent past its interval plus
 * grace, BugBarn opens an issue; the next "ok" check-in resolves it. Resolves to
 * false when the SDK is not initialised or the transport cannot carry check-ins.
 * Delivery is asynchronous: call flush() before a short-lived process exits.
 */
export function checkIn(slug: string, status: CheckInStatus = "ok", options: CheckInOptions = {}): Promise<boolean> {
  return client.checkIn(slug, status, options);
}

export function flush(timeoutMs?: number): Promise<boolean> {
  return client.flush(timeoutMs);
}

export function shutdown(timeoutMs?: number): Promise<boolean> {
  return client.shutdown(timeoutMs);
}

export function getApiKey(): string {
  return client.getApiKey();
}

export { createTransport };
export { uploadSourceMap, createSourceMapUploader };
export { setUser, clearUser } from "./user.js";
export { addBreadcrumb, clearBreadcrumbs } from "./breadcrumbs.js";
export { createBugBarnDestination } from "./pino-transport.js";
export type { BugBarnTransportOptions } from "./pino-transport.js";
export type { CheckInOptions, CheckInStatus } from "./types.js";
