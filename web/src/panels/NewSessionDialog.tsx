import { useEffect, useState } from "react";
import { Modal } from "./ui/Modal";
import { ErrorLine } from "./ui/bits";
import { rest } from "./api";
import { FolderPicker } from "./FolderPicker";
import { startNewSession } from "./sessionActions";
import { errorText } from "./toasts";
import { recentCwds, rememberCwd } from "../app/newSession";
import { NewSessionModel } from "./NewSessionModel";

const THINKING = ["", "off", "minimal", "low", "medium", "high", "max"];

/** `/new [--name "n" --] [prompt]` argument form of the TUI. */
export function parseNewArgs(args: string): { name: string; prompt: string } {
  const match = args.match(/^\s*--name\s+(?:"([^"]*)"|(\S+))\s*(?:--\s*)?([\s\S]*)$/);
  if (!match) return { name: "", prompt: args.trim() };
  return { name: match[1] ?? match[2] ?? "", prompt: match[3].trim() };
}

export function NewSessionDialog({ args, onClose }: { args: string; onClose: () => void }) {
  const initial = parseNewArgs(args);
  const [cwd, setCwd] = useState("");
  const [name, setName] = useState(initial.name);
  const [prompt, setPrompt] = useState(initial.prompt);
  const [model, setModel] = useState("");
  const [thinking, setThinking] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [suggestions, setSuggestions] = useState(recentCwds);
  const [browsing, setBrowsing] = useState(false);

  useEffect(() => {
    rest.info().then((info) => setCwd((current) => current || info.cwd), () => undefined);
  }, []);

  useEffect(() => {
    if (!cwd.includes("/")) return;
    const slash = cwd.lastIndexOf("/");
    const base = cwd.slice(0, slash + 1) || "/";
    const timer = window.setTimeout(() => {
      rest.files(base, cwd.slice(slash + 1)).then(
        (result) => {
          setSuggestions([...new Set([...result.entries.filter(e => e.isDir).map(e => e.path).slice(0, 8), ...recentCwds()])]);
        },
        () => undefined,
      );
    }, 200);
    return () => window.clearTimeout(timer);
  }, [cwd]);

  const submit = async () => {
    if (browsing) return;
    setBusy(true);
    setError("");
    try {
      const [provider, ...rest_] = model.includes("/") ? model.split("/") : ["", model];
      await startNewSession({ cwd, name, prompt, provider: provider || undefined, model: rest_.join("/") || undefined, thinking: thinking || undefined });
      rememberCwd(cwd);
      onClose();
    } catch (reason) {
      setError(errorText(reason));
      setBusy(false);
    }
  };

  return (
    <Modal
      title="New session"
      onClose={onClose}
      footer={
        <>
          <button className="bh-btn" onClick={onClose}>Cancel</button>
          <button className="bh-btn bh-btn-primary" disabled={busy || browsing || !cwd.trim()} onClick={() => void submit()}>
            {busy ? "Starting…" : prompt.trim() ? "Start and send" : "Start"}
          </button>
        </>
      }
    >
      <form
        className="flex flex-col gap-3"
        onSubmit={(event) => {
          event.preventDefault();
          if (!busy && cwd.trim()) void submit();
        }}
      >
        <label className="flex flex-col gap-1 text-sm">
          <span className="text-muted">Working directory</span>
          <div className="flex gap-2">
            <input className="bh-input font-mono" list="bh-cwds" value={cwd} onChange={(e) => setCwd(e.target.value)} data-autofocus spellCheck={false} />
            <button type="button" className="bh-btn shrink-0" onClick={() => setBrowsing(!browsing)}>Browse…</button>
          </div>
          <datalist id="bh-cwds">{suggestions.map((s) => <option key={s} value={s} />)}</datalist>
        </label>
        {browsing ? <FolderPicker start={cwd} onPick={(dir) => { setCwd(dir); setBrowsing(false); }} onCancel={() => setBrowsing(false)} /> : null}
        <details open={Boolean(initial.name || initial.prompt)}><summary className="cursor-pointer text-sm text-muted">Advanced</summary>
        <label className="flex flex-col gap-1 text-sm">
          <span className="text-muted">Name <span className="text-dim">(optional)</span></span>
          <input className="bh-input" value={name} onChange={(e) => setName(e.target.value)} />
        </label>
        <label className="flex flex-col gap-1 text-sm">
          <span className="text-muted">Initial prompt <span className="text-dim">(optional)</span></span>
          <textarea className="bh-input min-h-24! resize-y" value={prompt} onChange={(e) => setPrompt(e.target.value)} />
        </label>
          <label className="flex flex-col gap-1 text-sm">
            <span className="text-muted">Thinking level</span>
            <select className="bh-input" value={thinking} onChange={(e) => setThinking(e.target.value)}>
              {THINKING.map((level) => <option key={level} value={level}>{level || "default"}</option>)}
            </select>
          </label>
        </details>
        <div className="flex flex-col gap-1 text-sm">
          <span className="text-muted">Model</span>
          <NewSessionModel value={model} onChange={setModel} />
        </div>
        <ErrorLine>{error}</ErrorLine>
        <button type="submit" hidden />
      </form>
    </Modal>
  );
}
