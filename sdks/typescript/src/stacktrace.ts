import type { StackFrame } from "./types.js";

export function normalizeError(error: unknown): Error {
  if (error instanceof Error) {
    return error;
  }

  if (typeof error === "string") {
    return new Error(error);
  }

  return new Error("Unknown error");
}

export function parseStacktrace(stack?: string): StackFrame[] | undefined {
  if (!stack) {
    return undefined;
  }

  const frames: StackFrame[] = [];
  const lines = stack.split("\n").map((line) => line.trim()).filter(Boolean);

  for (const line of lines.slice(1)) {
    const callMatch = /^at (?:(?<function>.+?) )?\((?<file>.+?):(?<line>\d+):(?<column>\d+)\)$/.exec(line);
    const bareMatch = /^at (?<file>.+?):(?<line>\d+):(?<column>\d+)$/.exec(line);
    const match = callMatch ?? bareMatch;

    if (!match?.groups) {
      continue;
    }

    const file = match.groups.file;
    const frame: StackFrame = {
      file,
      line: Number(match.groups.line),
      column: Number(match.groups.column),
    };

    if (match.groups.function) {
      frame.function = match.groups.function;
    }

    const moduleName = file.includes("/") ? file.split("/").slice(-1)[0] : undefined;
    if (moduleName) {
      frame.module = moduleName;
    }

    frames.push(frame);
  }

  return frames.length > 0 ? frames : undefined;
}
