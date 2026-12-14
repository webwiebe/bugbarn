export const DEFAULT_SHUTDOWN_TIMEOUT_MS = 2000;

/** What the process handlers need from the client that installs them. */
export interface ProcessHandlerTarget {
  captureException(error: unknown): Promise<void>;
  flush(timeoutMs?: number): Promise<boolean>;
  shutdown(timeoutMs?: number): Promise<boolean>;
}

// The handlers hang off the process, so they are installed once per process,
// whatever number of times init runs.
let handlersInstalled = false;

/**
 * Reports uncaught exceptions and unhandled rejections to target, drains it and
 * exits with status 1, and flushes on beforeExit.
 */
export function installDefaultHandlers(target: ProcessHandlerTarget): void {
  if (handlersInstalled) {
    return;
  }
  handlersInstalled = true;

  const reportAndExit = (reason: unknown): void => {
    void target.captureException(reason).finally(() => {
      void target.shutdown(DEFAULT_SHUTDOWN_TIMEOUT_MS).finally(() => {
        process.exit(1);
      });
    });
  };

  process.on("uncaughtException", (error: Error) => reportAndExit(error));
  process.on("unhandledRejection", (reason: unknown) => reportAndExit(reason));
  process.on("beforeExit", () => {
    void target.flush(DEFAULT_SHUTDOWN_TIMEOUT_MS);
  });
}
