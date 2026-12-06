// Linux end-to-end test: enter interactive mode in a PTY and intercept the browser opener.
import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtempSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { chromium } from "playwright";

if (!process.env.BEEHIVE_BIN) throw new Error("set BEEHIVE_BIN to the beehive binary");
const bin = resolve(process.env.BEEHIVE_BIN);
const cwd = mkdtempSync("/dev/shm/bh-no-session-");
const socket = join(cwd, "d.sock");
const urlPath = join(cwd, "opened");
const sessions = join(cwd, "sessions");
const sentinel = "private initial prompt fixture";
for (const dir of ["home", "agent", "bin", "sessions"]) mkdirSync(join(cwd, dir));
writeFileSync(join(cwd, "agent/settings.json"), JSON.stringify({ webServer: { enabled: false } }));
writeFileSync(join(cwd, "bin/xdg-open"), '#!/bin/sh\nprintf "%s\\n" "$1" > "$BH_OPEN_URL"\n', { mode: 0o700 });
const env = {
  HOME: join(cwd, "home"), TMPDIR: cwd, PATH: `${join(cwd, "bin")}:/usr/bin:/bin`,
  BEEHIVE_CODING_AGENT_DIR: join(cwd, "agent"), DO_NOT_TRACK: "1", UV_OFFLINE: "1",
  BH_OPEN_URL: urlPath,
};
let log = "", launch, browser;
function start(command, args, options = {}) {
  const child = spawn(command, args, { env, cwd, ...options });
  child.stdout.on("data", (chunk) => log += chunk);
  child.stderr.on("data", (chunk) => log += chunk);
  return child;
}
async function stop(child, group = false) {
  if (!child || child.exitCode !== null || child.signalCode !== null) return;
  const exited = once(child, "exit");
  if (group) process.kill(-child.pid, "SIGTERM");
  else child.kill("SIGTERM");
  await exited;
}
async function list() {
  const child = spawn(bin, ["list", "--daemon-socket", socket, "--json"], { env, cwd });
  let output = "";
  child.stdout.on("data", (chunk) => output += chunk);
  const [code] = await once(child, "close");
  if (code !== 0) throw new Error(`list exited ${code}`);
  const value = JSON.parse(output);
  const rows = Array.isArray(value) ? value : value.sessions;
  if (!Array.isArray(rows)) throw new Error("unexpected session list");
  return rows;
}
async function until(fn, failure, timeout = 15000) {
  const deadline = Date.now() + timeout;
  let lastError;
  while (Date.now() < deadline) {
    try {
      const value = await fn();
      if (value) return value;
    } catch (error) { lastError = error; }
    await new Promise((done) => setTimeout(done, 100));
  }
  throw new Error(failure, { cause: lastError });
}

const daemon = start(bin, ["--mode", "daemon", "--daemon-socket", socket]);
try {
  await until(list, "daemon not ready");
  const quote = (arg) => "'" + arg.replaceAll("'", "'\"'\"'") + "'";
  const args = [bin, "--daemon-socket", socket, "--session-dir", sessions, "--no-session", sentinel];
  launch = start("/usr/bin/script", ["-qefc", `exec ${args.map(quote).join(" ")}`, "/dev/null"], { detached: true });
  const url = await until(() => readFileSync(urlPath, "utf8").trim(), "launch URL not captured");
  if (new URL(url).hash !== "#/initial-launch" || decodeURIComponent(url).includes(sentinel)) {
    throw new Error("launch route invalid or exposed prompt");
  }
  browser = await chromium.launch();
  const context = await browser.newContext();
  const frames = [], replies = [];
  function watch(page) {
    page.on("websocket", (ws) => {
      ws.on("framesent", ({ payload }) => frames.push(JSON.parse(String(payload))));
      ws.on("framereceived", ({ payload }) => replies.push(JSON.parse(String(payload))));
    });
  }
  const page = await context.newPage();
  watch(page);
  await page.goto(url);
  await page.waitForURL(/#\/session\//);
  const create = await until(() => frames.find((f) => f.command?.type === "create"), "no create");
  if (create.command.lifecycle !== "client_owned" || create.command.noSession !== true || "sessionPath" in create.command) {
    throw new Error("create was not browser-owned and pathless");
  }
  const prompt = await until(() => frames.find((f) => f.command?.type === "prompt"), "no initial prompt");
  if (prompt.command.message !== sentinel) throw new Error("incorrect initial prompt");
  const receipt = await until(() => replies.find((f) => f.type === "response" && f.id === prompt.id), "prompt not acknowledged");
  if (!receipt.success) throw new Error(`prompt not admitted: ${receipt.error}`);
  const active = prompt.command.activeSessionId;
  const row = await until(async () => (await list()).find((s) => s.activeSessionId === active), "worker not found");
  if (row.sessionFile || row.sessionPath || readdirSync(sessions).length) throw new Error("in-memory worker leaked a transcript");

  await page.close();
  const revisit = await browser.newPage();
  watch(revisit);
  await revisit.goto(url);
  await revisit.getByText(/in-memory session launch has already been used/).waitFor({ timeout: 10000 });
  if (frames.filter((f) => f.command?.type === "create").length !== 1 || frames.filter((f) => f.command?.type === "prompt").length !== 1) {
    throw new Error("launch replayed");
  }
  // The supervisor grants a disconnected owner 30 seconds to reconnect.
  await until(async () => !(await list()).some((s) => s.activeSessionId === active), "owner disconnect did not remove worker", 50000);
  if (readdirSync(sessions).length) throw new Error("cleanup wrote a transcript");
  console.log("browser no-session: one create, one admitted prompt, no transcript, no replay, worker removed after close");
} catch (error) {
  console.error(error, log.slice(-3000));
  process.exitCode = 1;
} finally {
  try {
    await browser?.close();
  } finally {
    try {
      await stop(launch, true);
    } finally {
      await stop(daemon);
      rmSync(cwd, { recursive: true, force: true });
    }
  }
}
