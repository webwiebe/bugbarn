import { buildEnvelope } from "./envelope.js";
import { installAutoInterceptors } from "./interceptors.js";
import { DEFAULT_SHUTDOWN_TIMEOUT_MS, installDefaultHandlers } from "./process-handlers.js";
import { createTransport } from "./transport.js";
import type { BugBarnClientOptions, CaptureOptions, CheckInBody, CheckInOptions, CheckInStatus, Transport } from "./types.js";

function durationText(value: number | string | undefined, name: string): string | undefined {
  if (value === undefined || value === "") {
    return undefined;
  }
  if (typeof value === "string") {
    return value;
  }
  if (!Number.isFinite(value) || value <= 0) {
    throw new RangeError(`${name} must be a positive number of seconds`);
  }
  return `${value}s`;
}

async function withTimeout<T>(promise: Promise<T>, timeoutMs: number): Promise<T | false> {
  if (timeoutMs <= 0) {
    return promise;
  }

  let timeout: ReturnType<typeof setTimeout> | undefined;
  try {
    return await Promise.race([
      promise,
      new Promise<false>((resolve) => {
        timeout = setTimeout(() => resolve(false), timeoutMs);
      }),
    ]);
  } finally {
    if (timeout) {
      clearTimeout(timeout);
    }
  }
}

/**
 * The SDK's state: the transport and the settings every event carries. The
 * module in index.ts holds one instance and exposes its methods as functions.
 */
export class Client {
  private transport: Transport | null = null;
  private apiKey = "";
  private release: string | undefined;
  private dist: string | undefined;
  private project: string | undefined;
  private environment: string | undefined;

  init(options: BugBarnClientOptions): void {
    this.apiKey = options.apiKey;
    this.release = options.release ?? process.env.BUGBARN_RELEASE ?? undefined;
    this.dist = options.dist ?? process.env.BUGBARN_DIST ?? undefined;
    this.environment = options.environment ?? process.env.BUGBARN_ENVIRONMENT ?? undefined;
    this.project = options.project ?? process.env.BUGBARN_PROJECT ?? undefined;
    this.transport = options.transport ?? createTransport(options.apiKey, options.endpoint, this.project);

    if (options.installDefaultHandlers !== false) {
      installDefaultHandlers(this);
    }

    if (options.autoBreadcrumbs !== false) {
      installAutoInterceptors();
    }
  }

  async captureException(error: unknown, options?: CaptureOptions): Promise<void> {
    if (!this.transport) {
      return;
    }

    await this.transport.send(buildEnvelope(error, { release: this.release, dist: this.dist, environment: this.environment }, options));
  }

  async checkIn(slug: string, status: CheckInStatus = "ok", options: CheckInOptions = {}): Promise<boolean> {
    if (status !== "ok" && status !== "error") {
      throw new RangeError(`status must be "ok" or "error", got ${String(status)}`);
    }
    if (options.interval !== undefined && options.schedule) {
      throw new RangeError("pass interval or schedule, not both");
    }
    if (options.timezone && !options.schedule) {
      throw new RangeError("timezone needs a schedule");
    }
    const body: CheckInBody = { status };
    const interval = durationText(options.interval, "interval");
    const grace = durationText(options.grace, "grace");
    if (interval) {
      body.interval = interval;
    }
    if (grace) {
      body.grace = grace;
    }
    if (options.schedule) {
      body.schedule = options.schedule;
    }
    if (options.timezone) {
      body.timezone = options.timezone;
    }
    if (options.message) {
      body.message = options.message;
    }
    if (!this.transport?.sendCheckIn) {
      return false;
    }
    await this.transport.sendCheckIn(slug, body);
    return true;
  }

  async flush(timeoutMs?: number): Promise<boolean> {
    if (!this.transport) {
      return true;
    }

    const normalizedTimeout = timeoutMs ?? DEFAULT_SHUTDOWN_TIMEOUT_MS;
    const result = await withTimeout(this.transport.flush({ timeoutMs: normalizedTimeout }), normalizedTimeout);
    return result !== false;
  }

  async shutdown(timeoutMs?: number): Promise<boolean> {
    const drained = await this.flush(timeoutMs);
    this.transport = null;
    return drained;
  }

  getApiKey(): string {
    return this.apiKey;
  }
}
