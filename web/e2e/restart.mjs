// End-to-end: a daemon restart must leave an open session page working.
// Starts a throwaway daemon (isolated HOME/env, own socket and web port), opens a session in headless
// Chromium, restarts the daemon, and asserts the page recovers: no error text, Kernel bash listing works.
// Usage: BEEHIVE_BIN=path/to/beehive node e2e/restart.mjs   (see `make web-e2e`)
import { spawn } from "node:child_process";
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { join } from "node:path";
import { chromium } from "playwright";

const bin = process.env.BEEHIVE_BIN;
if (!bin) throw new Error("set BEEHIVE_BIN to the beehive binary");
const tmp = mkdtempSync("/dev/shm/bh-web-e2e-");
const port = await new Promise((resolve) => {
  const s = createServer().listen(0, "127.0.0.1", () => {
    const { port } = s.address();
    s.close(() => resolve(port));
  });
});
mkdirSync(join(tmp, "agent"));
const token = "e2etoken";
writeFileSync(join(tmp, "agent/web-token"), token);
writeFileSync(join(tmp, "agent/settings.json"), JSON.stringify({ webServer: { enabled: true, port } }));
const sessionPath = join(tmp, "agent", "restart-fixture.jsonl");
const sentinel = "Transcript row preserved across daemon restart.";
const timestamp = "2026-01-01T00:00:00.000Z";
writeFileSync(sessionPath, [
  { type: "session", version: 3, id: "restart-fixture", cwd: tmp, timestamp },
  { type: "message", id: "fixture-user", parentId: null, timestamp,
    message: { role: "user", content: sentinel, timestamp: Date.parse(timestamp) } },
].map((row) => JSON.stringify(row)).join("\n") + "\n");
const base = `http://127.0.0.1:${port}`;
let daemon = null;
let log = "";

function startDaemon() {
  // No inherited BEEHIVE_*/RLM_* env: this daemon must never touch the user's.
  const env = { HOME: tmp, PATH: `/usr/bin:/bin:${process.env.HOME}/.cargo/bin`, TMPDIR: tmp, BEEHIVE_CODING_AGENT_DIR: join(tmp, "agent"), DO_NOT_TRACK: "1" };
  daemon = spawn(bin, ["--mode", "daemon", "--daemon-socket", join(tmp, "d.sock")], { env, stdio: ["ignore", "pipe", "pipe"] });
  daemon.stdout.on("data", (d) => (log += d));
  daemon.stderr.on("data", (d) => (log += d));
}
async function stopDaemon() {
  const child = daemon;
  daemon = null;
  if (!child || child.exitCode !== null || child.signalCode !== null) return;
  const exited = new Promise((r) => child.once("exit", r));
  child.kill("SIGTERM");
  await exited;
}
async function waitUp() {
  for (let i = 0; i < 200; i++) {
    try {
      if ((await fetch(base)).status < 500) return;
    } catch {}
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new Error(`daemon web server did not come up\n${log}`);
}
/** Create a session over the page's own wire connection (what the UI's "new session" does). */
const createSession = (page, cwd) =>
  page.evaluate(
    ({ cwd, sessionPath }) =>
      new Promise((resolve, reject) => {
        const ws = new WebSocket(`ws://${location.host}/ws`);
        const timer = setTimeout(() => reject(new Error("create timed out")), 30000);
        ws.onmessage = (e) => {
          const frame = JSON.parse(e.data);
          if (frame.type === "daemon_hello") {
            const version = Math.min(frame.protocol?.version ?? 7, 7);
            ws.send(JSON.stringify({ type: "command", id: "c1", protocol: { name: "beehive.daemon", version }, clientId: "e2e", command: { type: "create", sessionPath, config: { cwd, executionMode: "interactive" } } }));
          } else if (frame.type === "response" && frame.id === "c1") {
            clearTimeout(timer);
            ws.close();
            frame.success ? resolve(frame.data.activeSessionId ?? frame.data.id) : reject(new Error(frame.error));
          }
        };
      }),
    { cwd, sessionPath },
  );

const BAD = /Unknown active session|Could not attach|kernel is not running|failed to render|not connected/i;
const fail = (msg) => {
  throw new Error(msg);
};
let browser;
try {
  startDaemon();
  await waitUp();
  browser = await chromium.launch();
  const page = await browser.newPage();
  await page.goto(`${base}/?token=${token}`);
  const id = await createSession(page, tmp);
  const pageErrors = [];
  page.on("pageerror", (e) => pageErrors.push(String(e)));
  await page.goto(`${base}/#/session/${encodeURIComponent(id)}`);
  const kernel = page.locator("[aria-label=Inspector]");
  const ready = async (label) => {
    await kernel.getByText("Kernel bash").waitFor({ timeout: 30000 });
    await kernel.getByText("No bash activity").waitFor({ timeout: 30000 });
    await page.getByRole("log", { name: "Conversation" }).getByText(sentinel, { exact: true }).waitFor({ timeout: 30000 });
    const body = await page.locator("body").innerText();
    if (BAD.test(body)) fail(`${label}: error text on page:\n${body.match(BAD)[0]}`);
  };
  if (!(await kernel.isVisible())) await page.keyboard.press("Control+i");
  await ready("before restart");

  await stopDaemon();
  await page.getByText(/connecting/i).first().waitFor({ timeout: 15000 });
  startDaemon();
  await waitUp();

  // The page reconnects with backoff, resumes the session under a new id and keeps working.
  await page.waitForFunction((old) => location.hash.startsWith("#/session/") && !location.hash.includes(encodeURIComponent(old)), id, { timeout: 60000 });
  await ready("after restart");
  const welcome = page.locator(".fixed.inset-0", { hasText: "Welcome to Beehive" });
  if (await welcome.isVisible()) await welcome.getByText("✕").click(); // first-run onboarding modal
  // Panels opened after the restart address the session too.
  await kernel.getByRole("button", { name: "Edit" }).click();
  const contextDialog = page.getByRole("dialog");
  const editor = contextDialog.locator("textarea");
  await editor.waitFor({ timeout: 15000 });
  if (!(await editor.inputValue()).includes(sentinel)) fail("edit-context panel did not load the restored transcript");
  const dialog = await contextDialog.innerText();
  if (BAD.test(dialog) || /error/i.test(dialog)) fail(`edit-context panel shows an error:\n${dialog}`);
  if (pageErrors.length) fail(`uncaught page errors:\n${pageErrors.join("\n")}`);
  console.log("web-e2e: ok");
} catch (error) {
  console.error(`web-e2e: FAILED\n${error.stack ?? error}\n--- daemon log ---\n${log.slice(-3000)}`);
  process.exitCode = 1;
} finally {
  await browser?.close();
  await stopDaemon();
  rmSync(tmp, { recursive: true, force: true });
}
