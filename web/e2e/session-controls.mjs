// Exercise the composer and its controls without a daemon or a real account.
import assert from "node:assert/strict";
import { chromium } from "playwright";
import { createServer } from "vite";

const fixture = `
  import "/src/styles.css";
  import { createElement as h } from "react";
  import { createRoot } from "react-dom/client";
  import { HomeComposer } from "/src/app/HomeComposer";
  import { StatusBar } from "/src/chat/StatusBar";
  import { SettingsPanel } from "/src/panels/SettingsPanel";
  import { useChat } from "/src/chat/store";
  import { wire } from "/src/wire";
  window.commands = [];
  wire.call = async command => {
    window.commands.push(command);
    if (command.type === "create") return { activeSessionId: "created" };
  };
  useChat.setState({ activeSessionId: "example" });
  const root = createRoot(document.querySelector("#root"));
  window.openHome = () => root.render(h(HomeComposer));
  window.openSettings = () => root.render(h(SettingsPanel));
  root.render(h("div", { style: { marginTop: "55vh" } }, h(HomeComposer), h(StatusBar)));
`;
const server = await createServer({
  plugins: [{ name: "fixture", resolveId: id => id === "/fixture.js" ? id : null, load: id => id === "/fixture.js" ? fixture : null }],
  server: { host: "127.0.0.1", port: 0, hmr: false }, logLevel: "error",
});
let browser;
try {
  await server.listen();
  browser = await chromium.launch();
  const page = await browser.newPage();
  page.setDefaultTimeout(4000);
  const origin = server.resolvedUrls.local[0];
  let settings = {};
  let note;
  await page.route("**/api/**", route => {
    const { pathname, searchParams } = new URL(route.request().url());
    const request = route.request();
    if (pathname === "/api/settings") {
      if (request.method() === "PUT") settings = { ...settings, ...request.postDataJSON() };
      return route.fulfill({ json: settings });
    }
    if (pathname === "/api/harness") {
      if (request.method() === "POST") {
        note = { ...request.postDataJSON(), id: "example", scope: "global", kind: "prompt", version: (note?.version ?? 0) + 1 };
        return route.fulfill({ json: { entry: note } });
      }
      if (request.method() === "DELETE") note = undefined;
      return route.fulfill({ json: { entries: note ? [note] : [] } });
    }
    if (pathname === "/api/files") {
      const dir = searchParams.get("cwd");
      if (dir === "/gone") return route.fulfill({ status: 404, body: "No such file or directory" });
      const entries = dir === "/projects" ? ["beehive", "samples"].map(name => ({ isDir: true, path: `/projects/${name}` })) : [];
      return route.fulfill({ json: { dir, entries } });
    }
    const models = ["test/Alpha", "test/Beta", "test/Hidden"].map(selector => ({ selector, name: selector.split("/")[1], allowed: selector !== "test/Hidden" }));
    const json = pathname === "/api/global-models" ? { unrestricted: false, models } : { cwd: "/projects" };
    return route.fulfill({ json });
  });
  await page.route(origin, route => route.fulfill({ contentType: "text/html", body: '<div id="root"></div>' }));
  await page.goto(origin);
  await page.evaluate(async () => {
    await import("/fixture.js");
  });
  const model = page.getByLabel("Model", { exact: true });
  await model.waitFor();
  const before = await model.boundingBox();
  await model.focus();
  await page.evaluate(async () => { await Promise.all(document.getAnimations().filter(a => a instanceof CSSTransition).map(a => a.finished)); });
  assert.equal((await model.boundingBox()).x, before.x, "Focusing the model control moved it");
  await model.click();
  const beta = page.getByRole("option", { name: /Beta/ });
  await beta.waitFor();
  assert.equal(await page.getByRole("option", { name: /Hidden/ }).count(), 0);
  await page.getByRole("textbox", { name: "Search models" }).fill("bet");
  assert.equal(await page.getByRole("option").count(), 1);
  await beta.click();
  assert.match(await model.innerText(), /Beta/);
  const folder = page.getByRole("button", { name: "Choose folder" });
  await folder.click();
  const path = page.getByRole("textbox", { name: "Folder path" });
  const pick = page.getByRole("button", { name: "Use this folder" });
  await page.getByTitle("/projects/beehive").click();
  await page.getByText("No subfolders").waitFor();
  await page.getByRole("button", { name: "Up one folder" }).click();
  await page.getByTitle("/projects/samples").waitFor();
  await path.fill("/gone");
  await path.press("Enter");
  await page.getByText("No such file or directory").waitFor();
  assert.equal(await pick.isDisabled(), true);
  await path.fill("/projects/samples");
  await path.press("Enter");
  await pick.click();
  assert.equal(await folder.getAttribute("title"), "/projects/samples");
  assert.equal(await page.evaluate(async () => !!(await import("/src/chat/model.ts")).resolveCommand("fork")), false);
  await page.getByRole("button", { name: "Fork session" }).click();
  assert.deepEqual(await page.evaluate(async () => (await import("/src/panels/store.ts")).usePanel.getState().open),
    { name: "fork", activeSessionId: "example", args: "" });
  const button = name => page.getByRole("button", { name, exact: true });
  const attach = async files => {
    const [chooser] = await Promise.all([page.waitForEvent("filechooser"), button("Attach file").click()]);
    await chooser.setFiles(files);
    await button("Remove attachment").nth(files.length - 1).waitFor();
  };
  const send = async (message, images) => {
    await button("Send").click();
    await page.waitForFunction(() => window.commands.some(c => c.type === "prompt"));
    const commands = await page.evaluate(() => window.commands.splice(0));
    assert.deepEqual(commands.map(c => c.type), ["create", "prompt"]);
    assert.equal(commands[1].activeSessionId, "created");
    assert.equal(commands[1].message, message);
    assert.deepEqual(commands[1].images, images);
  };
  const noteFile = { name: "note.txt", mimeType: "text/plain", buffer: Buffer.from("hello") };
  const notePayload = { type: "file", name: "note.txt", mimeType: "text/plain", data: "aGVsbG8=" };
  const gif = "R0lGODlhAQABAIAAAAAAAP///ywAAAAAAQABAAACAUwAOw==";
  assert.equal(await button("Attach file").isVisible(), true, "Attach file missing on HomeComposer");
  assert.equal(await button("Send").isDisabled(), true);
  await attach([noteFile, { ...noteFile, name: "discard.txt" }, { name: "dot.gif", mimeType: "image/gif", buffer: Buffer.from(gif, "base64") }]);
  await page.getByAltText("dot.gif").waitFor();
  await page.getByText("discard.txt").waitFor();
  await button("Remove attachment").nth(1).click();
  assert.equal(await page.getByText("discard.txt").count(), 0);
  await page.getByRole("textbox").fill("Review these");
  await send("Review these", [notePayload, { type: "image", mimeType: "image/gif", data: gif }]);

  await page.evaluate(() => window.openHome());
  await button("Remove attachment").first().waitFor({ state: "detached" });
  await attach([noteFile]);
  await send("", [notePayload]);

  await page.evaluate(() => window.openSettings());
  await button("Manage prompts").click();
  for (const [tab, noun, label] of [["System prompts", "prompt", "Instructions"], ["Harness notes", "note", "Note"]]) {
    await page.getByRole("tab", { name: tab }).click();
    await button(`Add ${noun}`).click();
    await page.getByLabel("Title", { exact: true }).fill("Writing");
    const save = button(`Save ${noun}`);
    assert.equal(await save.isDisabled(), true);
    await page.getByLabel(label, { exact: true }).fill("Use examples");
    await save.click();
    await page.getByText("Writing", { exact: true }).click();
    await page.getByLabel(label, { exact: true }).fill("More examples");
    await save.click();
    await page.getByText("More examples", { exact: true }).click();
    await button("Delete").click();
    await button(`Delete ${noun}?`).click();
    await page.getByText(`No global ${noun}s yet`).waitFor();
  }
  assert.deepEqual(settings.globalSystemPrompts, []);
  assert.equal(note, undefined);
} finally {
  await browser?.close();
  await server.close();
}
