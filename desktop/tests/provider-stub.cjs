// Offline protocol fixture, not evidence that a real provider restores a TUI.
const { createServer } = require("node:http");
const { spawn } = require("node:child_process");
const { readFileSync, writeFileSync, appendFileSync } = require("node:fs");
const { randomUUID } = require("node:crypto");
const args = process.argv.slice(2);
const portIndex = args.indexOf("--port");
if (portIndex === -1)
  throw new Error("OpenCode fixture requires explicit loopback port");
const statePath = process.env.AF_STUB_STATE;
if (process.env.AF_STUB_LAUNCH_LOG)
  appendFileSync(process.env.AF_STUB_LAUNCH_LOG, "opencode\n");
let sessions = {};
try {
  sessions = JSON.parse(readFileSync(statePath, "utf8"));
} catch {}
const server = createServer(async (request, response) => {
  try {
    sessions = JSON.parse(readFileSync(statePath, "utf8"));
  } catch {}
  const auth =
    "Basic " +
    Buffer.from("opencode:" + process.env.OPENCODE_SERVER_PASSWORD).toString(
      "base64",
    );
  if (request.headers.authorization !== auth) {
    response.writeHead(401).end();
    return;
  }
  const url = new URL(request.url, "http://127.0.0.1");
  const chunks = [];
  for await (const chunk of request) chunks.push(chunk);
  const body = chunks.length ? JSON.parse(Buffer.concat(chunks)) : {};
  let result;
  if (url.pathname === "/config")
    result = JSON.parse(process.env.OPENCODE_CONFIG_CONTENT ?? "{}");
  else if (url.pathname === "/session/status")
    result = Object.fromEntries(
      Object.keys(sessions).map((id) => [id, { type: "idle" }]),
    );
  else if (
    request.method === "POST" &&
    url.pathname.endsWith("/prompt_async")
  ) {
    const session = sessions[url.pathname.split("/")[2]];
    if (!session) {
      response.writeHead(404).end();
      return;
    }
    session.prompts ??= [];
    session.prompts.push(body);
    writeFileSync(statePath, JSON.stringify(sessions));
    process.stdout.write(
      "\nAF_NATIVE_PROMPT_RECEIVED\n" +
        body.parts.map((part) => part.text ?? "").join("\n") +
        "\n\u001b[6n",
    );
    response.writeHead(204).end();
    return;
  } else if (url.pathname === "/global/health") {
    if (process.env.AF_STUB_HEALTH_DELAY_MS)
      await new Promise((resolve) =>
        setTimeout(resolve, Number(process.env.AF_STUB_HEALTH_DELAY_MS)),
      );
    result = { healthy: true };
  } else if (request.method === "POST" && url.pathname === "/session") {
    const id = "ses_" + randomUUID().replaceAll("-", "");
    result = { id, directory: process.cwd(), title: body.title };
    sessions[id] = result;
    writeFileSync(statePath, JSON.stringify(sessions));
  } else if (request.method === "GET" && url.pathname.includes("/message/")) {
    result = sessions[url.pathname.split("/")[2]]?.message;
    if (!result || result.info.id !== url.pathname.split("/")[4]) {
      response.writeHead(404).end();
      return;
    }
  } else if (request.method === "GET" && url.pathname.endsWith("/message")) {
    const session = sessions[url.pathname.split("/")[2]];
    if (!session) {
      response.writeHead(404).end();
      return;
    }
    result = [
      session.message,
      ...(session.prompts ?? []).map((prompt) => ({
        info: { id: prompt.messageID, sessionID: session.id, role: "user" },
        parts: prompt.parts,
      })),
    ].filter(Boolean);
  } else if (request.method === "GET" && url.pathname.startsWith("/session/")) {
    result = sessions[url.pathname.split("/")[2]];
    if (!result) {
      response.writeHead(404).end();
      return;
    }
  } else if (url.pathname === "/tui/select-session") {
    result = !!sessions[body.sessionID];
    if (result)
      process.stdout.write(
        sessions[body.sessionID].message?.parts
          .map((part) => part.text ?? "")
          .join("\n") + "\n",
      );
  } else if (request.method === "POST" && url.pathname.endsWith("/message")) {
    const session = sessions[url.pathname.split("/")[2]];
    session.message = {
      info: { id: body.messageID, sessionID: session.id, role: "user" },
      parts: body.parts,
    };
    writeFileSync(statePath, JSON.stringify(sessions));
    result = {};
  } else {
    response.writeHead(404).end();
    return;
  }
  response.setHeader("Content-Type", "application/json");
  response.end(JSON.stringify(result));
});
server.listen(Number(args[portIndex + 1]), "127.0.0.1", () => {
  process.stdout.write("AF_STUB_READY\n");
  const shell = spawn("/bin/sh", ["-i"], { stdio: "inherit" });
  shell.on("exit", (code) => server.close(() => process.exit(code ?? 0)));
});
