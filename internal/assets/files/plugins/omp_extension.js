// Managed by agent-brain (omp extension v2)
import { execFile } from "node:child_process";

const CLI_BIN = __CLI_BIN__;
const MAX_SESSIONS = 200;

function runSessionStart(payload) {
  return new Promise((resolve) => {
    try {
      const child = execFile(
        CLI_BIN,
        ["hook", "session-start", "--harness", "plain"],
        { timeout: 3000, maxBuffer: 512 * 1024 },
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

  pi.on("before_agent_start", async (_event, ctx) => {
    try {
      const sessionId = ctx?.sessionManager?.getSessionId?.() || `omp-${process.pid}`;
      if (bootstrapped.has(sessionId)) return undefined;
      trackBoundedSet(bootstrapped, sessionId);

      const cwd = ctx?.cwd || process.cwd();
      const baseline = await runSessionStart({ cwd, session_id: sessionId });
      if (!baseline) return undefined;
      return {
        message: {
          customType: "agent-brain-context",
          content: baseline,
          display: false,
        },
      };
    } catch {
      return undefined;
    }
  });
}
