// Managed by agent-brain (opencode v2)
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

export default {
  id: "agent-brain.memory",
  async setup(ctx) {
    if (typeof ctx?.session?.hook !== "function") return;
    const bootstrapped = new Set();

    await ctx.session.hook("prompt", async (ev) => {
      try {
        const sessionID = ev?.sessionID;
        if (!sessionID || bootstrapped.has(sessionID)) return;
        trackBoundedSet(bootstrapped, sessionID);

        let cwd = ctx?.location?.directory || process.cwd();
        try {
          const got = await ctx.session?.get?.({ sessionID });
          const info = got?.data ?? got;
          if (typeof info?.location?.directory === "string" && info.location.directory) {
            cwd = info.location.directory;
          }
        } catch {}

        const baseline = await runSessionStart({ cwd, session_id: sessionID });
        if (baseline) {
          await ctx.session?.instructions?.entry?.put?.({
            sessionID,
            key: "agent-brain-baseline",
            value: baseline,
          });
        }
      } catch {}
    });
  },
};
