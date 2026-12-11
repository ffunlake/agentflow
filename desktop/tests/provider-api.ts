import { execFileSync } from "node:child_process";
import { z } from "zod";

export function nativeAPI(pid: number, directory: string) {
  const command = execFileSync(
    "ps",
    ["eww", "-p", String(pid), "-o", "command="],
    { encoding: "utf8" },
  );
  const port = command.match(/--port\s+(\d+)/)?.[1];
  const password = command.match(/OPENCODE_SERVER_PASSWORD=([^\s]+)/)?.[1];
  if (!port || !password)
    throw new Error("Owned provider API address unavailable");
  const headers = {
    Authorization: `Basic ${Buffer.from(`opencode:${password}`).toString("base64")}`,
  };
  return async (path: string, init?: RequestInit): Promise<unknown> => {
    const response = await fetch(
      `http://127.0.0.1:${port}${path}${path.includes("?") ? "&" : "?"}directory=${encodeURIComponent(directory)}`,
      { ...init, headers: { ...headers, ...init?.headers } },
    );
    if (!response.ok)
      throw new Error(`Provider API ${path} HTTP ${response.status}`);
    return response.status === 204 ? null : response.json();
  };
}

export async function privateMCP(pid: number, directory: string) {
  const api = nativeAPI(pid, directory);
  const config = z
    .object({
      mcp: z.object({
        agentflow: z.object({
          url: z.string().url(),
          headers: z.record(z.string(), z.string()),
        }),
      }),
    })
    .parse(await api("/config"));
  let sequence = 0;
  let sessionId = "";
  async function rpc(method: string, params: unknown = {}) {
    const response = await fetch(config.mcp.agentflow.url, {
      method: "POST",
      headers: {
        ...config.mcp.agentflow.headers,
        ...(sessionId ? { "Mcp-Session-Id": sessionId } : {}),
        "Content-Type": "application/json",
        Accept: "application/json, text/event-stream",
      },
      body: JSON.stringify({ jsonrpc: "2.0", id: ++sequence, method, params }),
    });
    sessionId = response.headers.get("mcp-session-id") ?? sessionId;
    if (!response.ok)
      throw new Error(`Private MCP ${method} HTTP ${response.status}`);
    const text = await response.text();
    const line = text.startsWith("data:")
      ? text
          .split("\n")
          .find((item) => item.startsWith("data:"))
          ?.slice(5)
          .trim()
      : text;
    return z
      .object({ result: z.unknown().optional(), error: z.unknown().optional() })
      .parse(JSON.parse(line ?? "{}"));
  }
  await rpc("initialize", {
    protocolVersion: "2024-11-05",
    capabilities: {},
    clientInfo: { name: "agentflow-offline-fixture", version: "1" },
  });
  await fetch(config.mcp.agentflow.url, {
    method: "POST",
    headers: {
      ...config.mcp.agentflow.headers,
      ...(sessionId ? { "Mcp-Session-Id": sessionId } : {}),
      "Content-Type": "application/json",
    },
    body: JSON.stringify({
      jsonrpc: "2.0",
      method: "notifications/initialized",
    }),
  });
  return { rpc, api };
}
