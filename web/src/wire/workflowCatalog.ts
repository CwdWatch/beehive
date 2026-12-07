// Preserve the JSON spelling of catalog choices before JavaScript rounds numbers.
// The ordinary wire decoder still handles all other frames and fields.
export function decodeWorkflowCatalog(text: string): any {
  const tokens = /"(?:\\.|[^"\\])*"|-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?|true|false|null|[{}\[\],:]/g;
  const parts = [...text.matchAll(tokens)];
  let i = 0;
  const edits: { start: number; end: number; text: string }[] = [];
  function value(path: string[]): void {
    const token = parts[i++][0];
    if (token === "{") {
      while (parts[i][0] !== "}") {
        const key = JSON.parse(parts[i++][0]) as string;
        i++; // colon
        value([...path, key]);
        if (parts[i][0] === ",") i++;
      }
      i++;
    } else if (token === "[") {
      const choices = path.length === 6 && path[0] === "data" && path[1] === "definitions" && path[3] === "inputFields" && path[5] === "choices";
      while (parts[i][0] !== "]") {
        const start = parts[i].index!;
        value([...path, "[]"]);
        if (choices) {
          const end = parts[i - 1].index! + parts[i - 1][0].length;
          edits.push({ start, end, text: JSON.stringify(text.slice(start, end)) });
        }
        if (parts[i][0] === ",") i++;
      }
      i++;
    }
  }
  value([]);
  for (const edit of edits.reverse()) text = text.slice(0, edit.start) + edit.text + text.slice(edit.end);
  return JSON.parse(text);
}
