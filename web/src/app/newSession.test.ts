import { expect, it } from "vitest";
import { chooseCwd } from "./newSession";

it("uses the open session, then the last folder, then the daemon default", () => {
  expect(chooseCwd("/open", ["/last"], "/default")).toBe("/open");
  expect(chooseCwd("", ["/last"], "/default")).toBe("/last");
  expect(chooseCwd("", [], "/default")).toBe("/default");
});
