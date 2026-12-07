export interface Config {
  token: string;
  host: string;
  port: number;
  authDir: string;
  sendPerMinute: number;
  bufferSize: number;
}

function intEnv(env: NodeJS.ProcessEnv, key: string, def: number, min: number, max: number): number {
  const raw = env[key];
  if (raw === undefined || raw === "") {
    return def;
  }
  const n = Number(raw);
  if (!Number.isInteger(n) || n < min || n > max) {
    throw new Error(`${key} must be an integer between ${min} and ${max}`);
  }
  return n;
}

/**
 * Reads the configuration from the environment. The token is required and must be long
 * enough to resist guessing; the host defaults to loopback.
 */
export function loadConfig(env: NodeJS.ProcessEnv): Config {
  // Trimmed like the backend trims the value it sends: a Secret created from a file ends in "\n".
  const token = (env["WA_BRIDGE_TOKEN"] ?? "").trim();
  if (token.length < 24) {
    throw new Error("WA_BRIDGE_TOKEN is required and must be at least 24 characters");
  }
  return {
    token,
    host: env["WA_BRIDGE_HOST"] || "127.0.0.1",
    port: intEnv(env, "WA_BRIDGE_PORT", 8787, 1, 65535),
    authDir: env["WA_AUTH_DIR"] || "/data/auth",
    sendPerMinute: intEnv(env, "WA_SEND_PER_MINUTE", 6, 1, 600),
    bufferSize: intEnv(env, "WA_BUFFER_SIZE", 500, 1, 10000),
  };
}
