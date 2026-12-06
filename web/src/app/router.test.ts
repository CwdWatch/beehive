import { expect, it } from "vitest";
import { hrefFor, parseRoute } from "./router";

it("carries the continuation directory and staged launch marker into the picker", () => {
  const original = parseRoute("#/sessions?continue=recent&path=%2Fa%26b%2Fsaved.jsonl&cwd=%2Fproject&sessionDir=%2Fa%26b&launch=1");
  if (original.name !== "sessions" || !original.continuation) throw new Error("expected a continuation");
  const { sessionDir, launch } = original.continuation;
  expect(parseRoute(hrefFor({ name: "sessions", picker: true, sessionDir, pickerLaunch: launch }))).toEqual({
    name: "sessions", picker: true, sessionDir: "/a&b", pickerLaunch: true,
  });
});
