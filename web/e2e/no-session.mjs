// Linux end-to-end test: enter interactive mode in a PTY and intercept the browser opener.
import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtempSync, mkdirSync, readFileSync, readdirSync, rmSync, unlinkSync, utimesSync, writeFileSync } from "node:fs";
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
writeFileSync(join(cwd, "agent/settings.json"), JSON.stringify({ onboardingCompleted: true, onboardingShown: true, webServer: { enabled: false } }));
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
  function launchInteractive(flags) {
    const args = [bin, "--daemon-socket", socket, "--session-dir", sessions, ...flags];
    return start("/usr/bin/script", ["-qefc", `exec ${args.map(quote).join(" ")}`, "/dev/null"], { detached: true });
  }
  launch = launchInteractive(["--no-session", sentinel]);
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
  const created = await until(() => replies.find(f => f.type === "response" && f.id === create.id), "create not acknowledged");
  const active = created.data?.activeSessionId;
  if (!created.success || !active || prompt.command.activeSessionId !== active) throw new Error("prompt targeted the wrong in-memory session");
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

  await revisit.close();
  await stop(launch, true);
  unlinkSync(urlPath);
  frames.length = replies.length = 0;
  const saved = join(sessions, "saved.jsonl");
  const savedCWD = join(cwd, "other-project");
  mkdirSync(savedCWD);
  const transcript = "Transcript row preserved on continue.";
  const timestamp = "2026-01-01T00:00:00Z";
  writeFileSync(saved, [
    { type: "session", version: 3, id: "continue-fixture", cwd: savedCWD, timestamp },
    { type: "message", id: "fixture-user", parentId: null, timestamp,
      message: { role: "user", content: transcript, timestamp: Date.parse(timestamp) } },
  ].map(row => JSON.stringify(row)).join("\n") + "\n");
  utimesSync(saved, new Date(timestamp), new Date(timestamp));
  const recent = join(sessions, "recent.jsonl");
  const recentTranscript = "Transcript row preserved on direct continue.";
  writeFileSync(recent, [
    { type: "session", version: 3, id: "more-recent", cwd, timestamp },
    { type: "message", id: "recent-user", parentId: null, timestamp,
      message: { role: "user", content: recentTranscript, timestamp: Date.parse(timestamp) } },
  ].map(row => JSON.stringify(row)).join("\n") + "\n");
  const recentTime = new Date("2026-01-02T00:00:00Z");
  utimesSync(recent, recentTime, recentTime);
  // Open the suggested file first: a prompt can advance the opened file's mtime.
  for (const mode of ["direct", "alternate"]) {
    launch = launchInteractive(["--continue", "--thinking", "off", sentinel]);
    const continueURL = await until(() => readFileSync(urlPath, "utf8").trim(), "continue URL not captured");
    if (decodeURIComponent(continueURL).includes(sentinel)) throw new Error("continue URL exposed prompt");
    const confirmation = await browser.newPage();
    watch(confirmation);
    let claims = 0;
    confirmation.on("request", req => {
      if (new URL(req.url()).pathname === "/api/initial-launch") claims++;
    });
    await confirmation.goto(continueURL);
    await confirmation.getByText("Most recent session for this directory: more-recent", { exact: true }).waitFor();
    let choice = confirmation.getByRole("button", { name: "Continue session", exact: true });
    if (mode === "alternate") {
      await confirmation.getByRole("button", { name: "Pick another", exact: true }).click();
      choice = confirmation.getByRole("tree", { name: "Agents" }).getByText(transcript, { exact: true });
    }
    await choice.waitFor();
    if (claims || frames.some(f => ["create", "prompt"].includes(f.command?.type))) {
      throw new Error(`${mode} continue started before selection`);
    }
    await choice.click();
    const expected = mode === "alternate" ? transcript : recentTranscript;
    await confirmation.getByRole("log", { name: "Conversation" }).getByText(expected, { exact: true }).waitFor();
    const sent = await until(() => frames.find(f => f.command?.type === "prompt"), "no confirmed initial prompt");
    const accepted = await until(() => replies.find(f => f.type === "response" && f.id === sent.id), "no confirmed prompt response");
    const creates = frames.filter(f => f.command?.type === "create");
    const opened = replies.find(f => f.type === "response" && f.id === creates[0]?.id);
    if (claims !== 1 || creates.length !== 1 || creates[0].command.sessionPath !== (mode === "alternate" ? saved : recent) ||
        creates[0].command.config.cwd !== (mode === "alternate" ? savedCWD : cwd) ||
        creates[0].command.config.thinking !== "off" || frames.filter(f => f.command?.type === "prompt").length !== 1 ||
        !opened?.success || !opened.data?.activeSessionId || sent.command.activeSessionId !== opened.data.activeSessionId ||
        sent.command.message !== sentinel || !accepted.success) {
      throw new Error(`incorrect ${mode} continuation handoff`);
    }
    console.log(`browser continue: ${mode} transcript opened with one handoff and accepted prompt`);
    await confirmation.close();
    await stop(launch, true);
    unlinkSync(urlPath);
    frames.length = replies.length = 0;
  }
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
