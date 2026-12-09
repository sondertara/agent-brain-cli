// Managed by agent-brain (opencode v1)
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

function setBoundedMap(map, key, val) {
  if (!map.has(key) && map.size >= MAX_SESSIONS) {
    const oldest = map.keys().next().value;
    if (oldest !== undefined) map.delete(oldest);
  }
  map.set(key, val);
}

export default async function ({ directory } = {}) {
  const baselines = new Map();
  const recalls = new Map();

  return {
    "chat.message": async (input, output) => {
      try {
        const sessionID = input?.sessionID;
        if (!sessionID) return;
        const cwd = directory || process.cwd();

        if (!baselines.has(sessionID)) {
          const baseline = await runHook("session-start", { cwd, session_id: sessionID });
          setBoundedMap(baselines, sessionID, baseline);
        }

        const parts = Array.isArray(output?.parts) ? output.parts : [];
        const text = parts
          .filter((p) => p?.type === "text" && typeof p?.text === "string")
          .map((p) => p.text)
          .join("\n")
          .trim();

        if (text) {
          const recall = await runHook("prompt-submit", {
            cwd,
            session_id: sessionID,
            prompt: text,
          });
          setBoundedMap(recalls, sessionID, recall);
        }
      } catch {}
    },

    "experimental.chat.system.transform": async (input, output) => {
      try {
        if (!Array.isArray(output?.system)) return;
        const sessionID = input?.sessionID;
        if (!sessionID) return;

        const baseline = baselines.get(sessionID);
        if (baseline) output.system.push(baseline);
        const recall = recalls.get(sessionID);
        if (recall) output.system.push(recall);
      } catch {}
    },
  };
}
