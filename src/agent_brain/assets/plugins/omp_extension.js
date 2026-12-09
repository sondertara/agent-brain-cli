// Managed by agent-brain (omp extension)
import { execFile } from "node:child_process";

const CLI_BIN = __CLI_BIN__;
const MAX_SESSIONS = 200;

function runHook(subcmd, payload) {
  return new Promise((resolve) => {
    try {
      const child = execFile(
        CLI_BIN,
        ["hook", subcmd, "--harness", "plain"],
        { timeout: 4000, maxBuffer: 512 * 1024 },
        (err, stdout) => {
          if (err || typeof stdout !== "string") {
            resolve("");
            return;
          }
          resolve(stdout.trim());
        },
      );
      child.on("error", () => resolve(""));
      if (child.stdin) {
        child.stdin.on("error", () => {});
        child.stdin.end(JSON.stringify(payload));
      }
    } catch {
      resolve("");
    }
  });
}

function trackBoundedSet(set, key) {
  if (!set.has(key) && set.size >= MAX_SESSIONS) {
    const oldest = set.values().next().value;
    if (oldest !== undefined) set.delete(oldest);
  }
  set.add(key);
}

export default function agentBrainExtension(pi) {
  if (typeof pi?.on !== "function") return;
  const bootstrapped = new Set();

  pi.on("before_agent_start", async (event, ctx) => {
    try {
      const cwd = ctx?.cwd || process.cwd();
      const sessionId = ctx?.sessionManager?.getSessionId?.() || `omp-${process.pid}`;
      const parts = [];

      if (!bootstrapped.has(sessionId)) {
        trackBoundedSet(bootstrapped, sessionId);
        const baseline = await runHook("session-start", { cwd, session_id: sessionId });
        if (baseline) parts.push(baseline);
      }

      const prompt = typeof event?.prompt === "string" ? event.prompt.trim() : "";
      if (prompt) {
        const recall = await runHook("prompt-submit", {
          cwd,
          session_id: sessionId,
          prompt,
        });
        if (recall) parts.push(recall);
      }

      if (parts.length === 0) return undefined;
      return {
        message: {
          customType: "agent-brain-context",
          content: parts.join("\n\n"),
          display: false,
        },
      };
    } catch {
      return undefined;
    }
  });
}
