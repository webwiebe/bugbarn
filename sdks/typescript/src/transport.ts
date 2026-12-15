import type { BugBarnEnvelope, CheckInBody, FlushOptions, Transport } from "./types.js";

const DEFAULT_ENDPOINT = "/api/v1/events";
const DEFAULT_FLUSH_TIMEOUT_MS = 2000;

// A relative endpoint stays relative, as in the Go and Python SDKs: a browser
// resolves it against the page, and where fetch cannot the request fails like any
// other failed send. Only the /api/ suffix is added (sdks/check-in-contract.json).
function resolveUrl(endpoint: string): string {
  return endpoint.includes("/api/") ? endpoint : endpoint.replace(/\/+$/, "") + DEFAULT_ENDPOINT;
}

function resolveCheckInUrl(endpoint: string, slug: string): string {
  const url = resolveUrl(endpoint);
  const base = url.includes("/api/") ? url.split("/api/")[0] : url.replace(/\/+$/, "");
  return `${base}/api/v1/monitors/${encodeURIComponent(slug)}/check-ins`;
}

export function createTransport(apiKey: string, endpoint = DEFAULT_ENDPOINT, project?: string): Transport {
  const queue: BugBarnEnvelope[] = [];
  let flushScheduled = false;
  let flushInFlight: Promise<void> | null = null;
  const checkIns = new Set<Promise<void>>();

  function requestHeaders(): Record<string, string> {
    const headers: Record<string, string> = {
      "content-type": "application/json",
      "x-bugbarn-api-key": apiKey,
    };
    if (project) {
      headers["x-bugbarn-project"] = project;
    }
    return headers;
  }

  // Check-ins start at once and flush() waits for them. A failed one is dropped
  // like an event the server could not take, and never thrown into the caller's job.
  async function sendCheckIn(slug: string, body: CheckInBody): Promise<void> {
    const request: Promise<void> = fetch(resolveCheckInUrl(endpoint, slug), {
      method: "POST",
      headers: requestHeaders(),
      body: JSON.stringify(body),
    })
      .then(() => undefined)
      .catch(() => undefined)
      .finally(() => {
        checkIns.delete(request);
      });
    checkIns.add(request);
  }

  async function send(event: BugBarnEnvelope): Promise<void> {
    queue.push(event);
    if (!flushScheduled) {
      flushScheduled = true;
      setTimeout(() => {
        void drain().catch(() => {});
      }, 0);
    }
  }

  async function drain(): Promise<void> {
    if (flushInFlight) {
      // Wait, then look again: the send that just ended may have started the
      // next batch, and that one is also ours to wait for.
      await flushInFlight;
      return drain();
    }

    flushScheduled = false;
    const batch = queue.splice(0, queue.length);
    if (batch.length === 0) {
      return;
    }

    flushInFlight = (async () => {
      // Each event is sent on its own. One the server rejects or the network
      // drops is lost alone, like a failed check-in, and never takes the rest
      // of its batch down with it.
      for (const event of batch) {
        try {
          await fetch(resolveUrl(endpoint), {
            method: "POST",
            headers: requestHeaders(),
            body: JSON.stringify(event),
          });
        } catch {
          // dropped
        }
      }
    })();

    try {
      await flushInFlight;
    } finally {
      flushInFlight = null;
      if (queue.length > 0) {
        void drain();
      }
    }
  }

  async function flush(options: FlushOptions = {}): Promise<boolean> {
    const timeoutMs = options.timeoutMs ?? DEFAULT_FLUSH_TIMEOUT_MS;
    const drainAll = async (): Promise<boolean> => {
      await drain();
      await Promise.all([...checkIns]);
      return true;
    };
    if (timeoutMs <= 0) {
      return drainAll();
    }

    let timeout: ReturnType<typeof setTimeout> | undefined;
    try {
      return await Promise.race([
        drainAll(),
        new Promise<boolean>((resolve) => {
          timeout = setTimeout(() => resolve(false), timeoutMs);
        }),
      ]);
    } finally {
      if (timeout) {
        clearTimeout(timeout);
      }
    }
  }

  return { send, sendCheckIn, flush };
}
