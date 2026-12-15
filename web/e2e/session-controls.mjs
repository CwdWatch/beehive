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
  import { useChat } from "/src/chat/store";
  useChat.setState({ activeSessionId: "example" });
  createRoot(document.querySelector("#root")).render(h("div", { style: { marginTop: "55vh" } }, h(HomeComposer), h(StatusBar)));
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
  await page.route("**/api/**", route => {
    const { pathname, searchParams } = new URL(route.request().url());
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
} finally {
  await browser?.close();
  await server.close();
}
