import { renderToStaticMarkup } from "react-dom/server";
import { expect, it, vi } from "vitest";
import { FolderPicker } from "./FolderPicker";

vi.mock("../app/newSession", () => ({ recentCwds: () => ["/deleted"] }));

it("cannot choose a recent folder until its listing has loaded", () => {
  const markup = renderToStaticMarkup(<FolderPicker start="" onPick={vi.fn()} onCancel={vi.fn()} />);
  expect(markup).toContain('value="/deleted"');
  expect(markup).toMatch(/<button[^>]* disabled[^>]*>Use this folder<\/button>/);
});
