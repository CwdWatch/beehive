import { useEffect, useState } from "react";
import { Composer } from "../chat/Composer";
import { rest, type GlobalModels } from "../panels/api";
import { FolderPicker } from "../panels/FolderPicker";
import { startNewSession } from "../panels/sessionActions";
import { errorText, toast } from "../panels/toasts";
import { Chip } from "../panels/ui/Chip";
import { Modal } from "../panels/ui/Modal";
import { shortPath } from "../panels/ui/format";
import { rememberCwd } from "./newSession";

export function EmptySessionComposer({ activeSessionId }: { activeSessionId?: string }) {
  const [text, setText] = useState("");
  const [cwd, setCwd] = useState("");
  const [model, setModel] = useState("");
  const [catalog, setCatalog] = useState<GlobalModels>();
  const [folderOpen, setFolderOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (activeSessionId) return;
    try { const recent = JSON.parse(localStorage.getItem("bh.recentCwds") ?? "[]"); if (Array.isArray(recent) && typeof recent[0] === "string") setCwd(recent[0]); } catch { /* Use daemon default. */ }
    void rest.info().then(info => setCwd(current => current || info.cwd), () => undefined);
    void rest.globalModels().then(setCatalog, () => undefined);
  }, [activeSessionId]);
  if (activeSessionId) return <div className="w-full max-w-[640px]"><Composer key={activeSessionId} /></div>;
  const submit = async () => {
    if (!text.trim() || !cwd || busy) return;
    setBusy(true);
    try {
      const [provider, ...parts] = model ? model.split("/") : [""];
      await startNewSession({ cwd, provider: provider || undefined, model: parts.join("/") || undefined, prompt: text });
      rememberCwd(cwd);
    } catch (error) { toast.error(errorText(error)); setBusy(false); }
  };
  return <div className="w-full max-w-[640px]">
    <form className="rounded-xl border border-line bg-surface p-3 focus-within:border-primary" onSubmit={event => { event.preventDefault(); void submit(); }}>
      <textarea autoFocus className="min-h-20 w-full resize-y bg-transparent text-[13px] !outline-none focus-visible:!outline-none" placeholder="Start a new session…" value={text} onChange={event => setText(event.target.value)} onKeyDown={event => { if (event.key === "Enter" && !event.shiftKey && !event.nativeEvent.isComposing) { event.preventDefault(); void submit(); } }} />
      <div className="flex justify-end"><button className="bh-btn bh-btn-primary" disabled={busy || !text.trim() || !cwd} type="submit" aria-label="Send">↑</button></div>
    </form>
    <div className="mt-2 flex items-center gap-1"><Chip title={cwd} onClick={() => setFolderOpen(true)}>{cwd ? shortPath(cwd, 2) : "Folder"}</Chip><select aria-label="Model" className="!w-auto max-w-36 rounded-md bg-transparent px-2 py-1 text-xs text-dim" value={model} onChange={event => setModel(event.target.value)}><option value="">Default model</option>{(catalog?.models ?? []).filter(m => catalog?.unrestricted || m.allowed).map(m => <option key={m.selector} value={m.selector}>{m.selector}</option>)}</select></div>
    {folderOpen ? <Modal title="Choose folder" onClose={() => setFolderOpen(false)}><FolderPicker start={cwd} onPick={dir => { setCwd(dir); rememberCwd(dir); setFolderOpen(false); }} onCancel={() => setFolderOpen(false)} /></Modal> : null}
  </div>;
}
