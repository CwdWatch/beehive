// Beehive desktop: a native window around the web UI the daemon serves (`webServer` setting,
// 127.0.0.1:7878 by default). It reads the login token from <agent-dir>/web-token, so no browser
// and no token copying is needed.
const { app, BrowserWindow, shell, Menu } = require("electron");
const { execFile, spawn } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

const agentDir = process.env.BEEHIVE_CODING_AGENT_DIR || path.join(os.homedir(), ".beehive");

function readJson(file) {
  try {
    return JSON.parse(fs.readFileSync(file, "utf8"));
  } catch {
    return {};
  }
}

function webUrl() {
  const port = readJson(path.join(agentDir, "settings.json")).webServer?.port ?? 7878;
  let token = "";
  try {
    token = fs.readFileSync(path.join(agentDir, "web-token"), "utf8").trim();
  } catch {
    /* the daemon writes it on first start */
  }
  return { origin: `http://127.0.0.1:${port}`, url: `http://127.0.0.1:${port}/?token=${token}` };
}

const boundsFile = path.join(app.getPath("userData"), "window.json");

function waitingPage(origin, problem) {
  const detail = problem
    ? `<p style="color:#f87171">${problem}</p>`
    : `<p style="font-size:12px;color:#71717a">Starting it&hellip;</p>`;
  const html = `<body style="margin:0;height:100vh;display:grid;place-items:center;background:#0a0a0a;color:#a1a1aa;font:14px system-ui;user-select:text">
    <div style="text-align:center"><div style="color:#f5c518;font-size:28px">&#x2B22;</div>
    <p>Waiting for the Beehive daemon at ${origin}&hellip;</p>${detail}</div></body>`;
  return `data:text/html;charset=utf-8,${encodeURIComponent(html)}`;
}

// Start the daemon: the installed systemd user unit when there is one, otherwise the beehive
// launcher in daemon mode (it picks the same socket every client uses).
function startDaemon(onProblem) {
  execFile("systemctl", ["--user", "start", "beehive-daemon.service"], (error) => {
    if (!error) return;
    const launcher = path.join(os.homedir(), ".local", "bin", "beehive");
    const child = spawn(launcher, ["--mode", "daemon"], { detached: true, stdio: "ignore" });
    child.on("error", (spawnError) => onProblem(`Could not start ${launcher}: ${spawnError.message}`));
    child.unref();
  });
}

function createWindow() {
  const saved = readJson(boundsFile);
  const win = new BrowserWindow({
    width: saved.width ?? 1400,
    height: saved.height ?? 900,
    x: saved.x,
    y: saved.y,
    minWidth: 480,
    minHeight: 400,
    backgroundColor: "#0a0a0a",
    title: "Beehive",
    icon: path.join(__dirname, "icon.png"),
    autoHideMenuBar: true,
    webPreferences: { contextIsolation: true, sandbox: true },
  });
  if (saved.maximized) win.maximize();

  const { origin } = webUrl();
  // Links that leave the local UI (docs, OAuth pages, gists) open in the system browser.
  win.webContents.setWindowOpenHandler(({ url }) => {
    if (!url.startsWith(origin)) void shell.openExternal(url);
    return { action: "deny" };
  });
  win.webContents.on("will-navigate", (event, url) => {
    if (!url.startsWith(origin) && !url.startsWith("data:")) {
      event.preventDefault();
      void shell.openExternal(url);
    }
  });

  // Show the waiting page once and start the daemon, then poll in the background and switch to
  // the UI when it answers; reloading the page on every attempt would make it flicker.
  let retry = null;
  const show = () => win.loadURL(webUrl().url);
  const poll = () => {
    fetch(webUrl().origin, { redirect: "manual" })
      .then(() => show())
      .catch(() => {
        retry = setTimeout(poll, 1000);
      });
  };
  fetch(origin, { redirect: "manual" })
    .then(() => show())
    .catch(() => {
      win.loadURL(waitingPage(origin));
      startDaemon((problem) => win.loadURL(waitingPage(origin, problem)));
      poll();
    });

  win.on("close", () => {
    clearTimeout(retry);
    const bounds = win.getNormalBounds();
    fs.mkdirSync(path.dirname(boundsFile), { recursive: true });
    fs.writeFileSync(boundsFile, JSON.stringify({ ...bounds, maximized: win.isMaximized() }));
  });
}

Menu.setApplicationMenu(
  Menu.buildFromTemplate([
    { label: "Beehive", submenu: [{ role: "reload" }, { role: "forceReload" }, { role: "toggleDevTools" }, { type: "separator" }, { role: "quit" }] },
    { role: "editMenu" },
    { label: "View", submenu: [{ role: "resetZoom" }, { role: "zoomIn" }, { role: "zoomOut" }, { type: "separator" }, { role: "togglefullscreen" }] },
  ]),
);

if (!app.requestSingleInstanceLock()) {
  app.quit();
} else {
  app.on("second-instance", () => {
    const [win] = BrowserWindow.getAllWindows();
    if (win) {
      if (win.isMinimized()) win.restore();
      win.focus();
    }
  });
  app.whenReady().then(createWindow);
  app.on("window-all-closed", () => app.quit());
}
