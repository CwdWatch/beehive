import { describe, expect, it, vi } from "vitest";
import { WireClient, WorkflowInput } from "../wire/client";
import { buildInput } from "./workflowInput";

describe("buildInput", () => {
  it("parses typed fields and skips empty optionals", () => {
    const fields = { q: { type: "string", required: true }, n: { type: "integer" }, f: { type: "boolean" }, o: { type: "object" } } as const;
    expect(buildInput(fields, { q: "hello", n: "3", f: "", o: '{"a":1}' })).toEqual({ json: '{"q":"hello","n":3,"o":{"a":1}}', errors: [] });
  });
  it("preserves JSON number tokens for workflow submission", () => {
    const result = buildInput({ n: { type: "integer" }, a: { type: "array" }, f: { type: "number" } }, { n: "9007199254740993", a: "[1.0,9007199254740993]", f: "1.0" });
    expect(result.json).toBe('{"n":9007199254740993,"a":[1.0,9007199254740993],"f":1.0}');
    expect(buildInput({ n: { type: "integer" } }, { n: "1.0" }).errors).toHaveLength(1);
  });
  it("reports errors", () => {
    expect(buildInput({ n: { type: "integer", required: true } }, { n: "x" }).errors).toHaveLength(1);
    expect(buildInput({ n: { type: "integer", required: true } }, {}).errors).toEqual(["n: required"]);
  });
});

it("sends the exact form JSON in the WebSocket command", async () => {
  let sent = "";
  class Socket {
    static OPEN = 1;
    readyState = 1;
    onmessage?: (event: { data: string }) => void;
    onclose?: () => void;
    send(text: string) { sent = text; }
  }
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("location", { protocol: "http:", host: "localhost" });
  vi.stubGlobal("window", globalThis);
  try {
    const client = new WireClient();
    client.connect();
    const socket = (client as unknown as { socket: Socket }).socket;
    socket.onmessage!({ data: '{"type":"daemon_hello"}' });
    const built = buildInput({ n: { type: "integer" }, values: { type: "array" } }, { n: "9007199254740993", values: "[1.0,9007199254740993]" });
    const pending = client.call({ type: "run_workflow", name: "test", input: new WorkflowInput(built.json!) });
    expect(sent).toContain('"input":{"n":9007199254740993,"values":[1.0,9007199254740993]}');
    const id = JSON.parse(sent).id;
    socket.onmessage!({ data: JSON.stringify({ type: "response", id, success: true }) });
    await pending;
  } finally {
    vi.unstubAllGlobals();
  }
});
