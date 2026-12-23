// Managed by agent-brain (opencode v1)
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

function setBoundedMap(map, key, val) {
  if (!map.has(key) && map.size >= MAX_SESSIONS) {
    const oldest = map.keys().next().value;
    if (oldest !== undefined) map.delete(oldest);
  }
  map.set(key, val);
}

export default async function ({ directory } = {}) {
  const baselines = new Map();

  return {
    "chat.message": async (input) => {
      try {
        const sessionID = input?.sessionID;
        if (!sessionID || baselines.has(sessionID)) return;
        const cwd = directory || process.cwd();
        const baseline = await runSessionStart({ cwd, session_id: sessionID });
        setBoundedMap(baselines, sessionID, baseline);
      } catch {}
    },

    "experimental.chat.system.transform": async (input, output) => {
      try {
        if (!Array.isArray(output?.system)) return;
        const sessionID = input?.sessionID;
        if (!sessionID) return;
        const baseline = baselines.get(sessionID);
        if (baseline) output.system.push(baseline);
      } catch {}
    },
  };
}
