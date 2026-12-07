// Turns the `/run` form fields into the JSON input object (rules of crates/bh-tui/src/workflow_form.rs).
export type FieldDef = { type: "string" | "number" | "integer" | "boolean" | "array" | "object" | "null"; required?: boolean; description?: string; choices?: unknown[] };

export function parseField(name: string, def: FieldDef, text: string): { value?: unknown; error?: string } {
  const trimmed = text.trim();
  if (trimmed === "" && def.type !== "string") return def.required ? { error: `${name}: required` } : {};
  try {
    switch (def.type) {
      case "string":
        if (text.trimStart().startsWith('"')) {
          const value = JSON.parse(text);
          return typeof value === "string" ? { value } : { error: `${name}: expected a string` };
        }
        return text === "" && !def.required ? {} : { value: text };
      case "boolean":
        if (trimmed === "true" || trimmed === "false") return { value: trimmed === "true" };
        return { error: `${name}: expected true or false` };
      case "integer": {
        JSON.parse(trimmed);
        if (!/^-?(0|[1-9]\d*)$/.test(trimmed)) return { error: `${name}: expected an integer` };
        const n = BigInt(trimmed);
        return n >= -9223372036854775808n && n <= 18446744073709551615n ? { value: n } : { error: `${name}: expected an integer` };
      }
      case "number": {
        const n = JSON.parse(trimmed);
        return typeof n === "number" ? { value: n } : { error: `${name}: expected a number` };
      }
      case "array": {
        const v = JSON.parse(trimmed);
        return Array.isArray(v) ? { value: v } : { error: `${name}: expected a JSON array` };
      }
      case "object": {
        const v = JSON.parse(trimmed);
        return v && typeof v === "object" && !Array.isArray(v) ? { value: v } : { error: `${name}: expected a JSON object` };
      }
      case "null":
        return { value: null };
    }
  } catch (error) {
    return { error: `${name}: ${(error as Error).message}` };
  }
}

export function buildInput(fields: Record<string, FieldDef>, texts: Record<string, string>): { json?: string; errors: string[] } {
  const entries: string[] = [];
  const errors: string[] = [];
  for (const [name, def] of Object.entries(fields)) {
    const result = parseField(name, def, texts[name] ?? "");
    if (result.error) errors.push(result.error);
    else if ("value" in result) {
      const text = texts[name] ?? "";
      const value = def.type === "string" ? JSON.stringify(result.value) : def.type === "null" ? "null" : text.trim();
      entries.push(`${JSON.stringify(name)}:${value}`);
    }
  }
  return errors.length ? { errors } : { json: `{${entries.join(",")}}`, errors };
}
