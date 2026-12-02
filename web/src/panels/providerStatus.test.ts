import { describe, expect, it } from "vitest";
import { cardModel, type ProviderStatus } from "./providerStatus";

const now = Date.parse("2026-12-02T00:00:00Z");
const base: ProviderStatus = { id: "x", login: "apiKey", state: "ok", modelCount: 0, details: [] };

describe("cardModel", () => {
  it("shows a subscription's identity, usage meters and Daybreak Blue models", () => {
    const card = cardModel(
      { ...base, id: "openai-codex", login: "oauth", account: "a@b.c", plan: "pro", weekly: { usedPercent: 100, resetsAt: "2026-12-02T03:00:00Z" }, daybreakBlueModels: ["gpt-6.2-sol"], modelCount: 4 },
      { "openai-codex": "ChatGPT" },
      now,
    );
    expect(card).toEqual({
      id: "openai-codex",
      title: "ChatGPT",
      login: "subscription",
      tone: "success",
      state: "ok",
      message: "",
      identity: "a@b.c · pro",
      meters: [{ label: "Weekly", percent: 100, tone: "error", resets: "in 3h" }],
      balance: "",
      rows: [{ label: "Daybreak Blue", value: "gpt-6.2-sol" }, { label: "Models", value: "4" }],
    });
  });
  it("shows a failed key as an error with its message and a balance as money", () => {
    expect(cardModel({ ...base, state: "error", message: "The login was rejected (HTTP 401)" }, {}, now)).toMatchObject({ title: "x", tone: "error", state: "error", message: "The login was rejected (HTTP 401)" });
    expect(cardModel({ ...base, balance: { amount: 0.88, currency: "USD" } }, {}, now).balance).toBe("$0.88");
  });
});
