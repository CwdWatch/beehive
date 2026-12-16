import { useEffect, useState } from "react";
import { useAttachments } from "../chat/useAttachments";
import { rest } from "../panels/api";
import { FolderPicker } from "../panels/FolderPicker";
import { startNewSession } from "../panels/sessionActions";
import { errorText, toast } from "../panels/toasts";
import { NewSessionModel } from "../panels/NewSessionModel";
import { Modal } from "../panels/ui/Modal";
import { shortPath } from "../panels/ui/format";
import { recentCwds, rememberCwd } from "./newSession";

export function HomeComposer() {
  const [text, setText] = useState("");
  const [cwd, setCwd] = useState("");
  const [model, setModel] = useState("");
  const [folderOpen, setFolderOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const files = useAttachments(busy);
  const canSend = !busy && !files.reading && !!cwd && (!!text.trim() || files.attachments.length > 0);
  useEffect(() => {
    setCwd(recentCwds()[0] ?? "");
    void rest.info().then(info => setCwd(current => current || info.cwd), () => undefined);
  }, []);
  const submit = async () => {
    if (!canSend) return;
    setBusy(true);
    try {
      const [provider, ...parts] = model ? model.split("/") : [""];
      await startNewSession({ cwd, provider: provider || undefined, model: parts.join("/") || undefined, prompt: text, attachments: files.attachments });
      rememberCwd(cwd);
    } catch (error) { toast.error(errorText(error)); setBusy(false); }
  };
  return <div className="mx-auto w-full max-w-[820px]">
    <form {...files.dropHandlers} className={`bh-glow rounded-xl border bg-surface p-3 ${files.dragging ? "border-primary" : "border-line"}`} onSubmit={event => { event.preventDefault(); void submit(); }}>
      {files.previews}
      <textarea rows={2} disabled={busy} onPaste={files.onPaste} className="w-full resize-none bg-transparent text-[13px] !outline-none focus-visible:!outline-none" placeholder="Start a new session…" value={text} onChange={event => setText(event.target.value)} onKeyDown={event => { if (event.key === "Enter" && !event.shiftKey && !event.nativeEvent.isComposing) { event.preventDefault(); void submit(); } }} />
      <div className="flex items-center gap-2">
        {files.picker}
        <button className="bh-btn bh-btn-primary ml-auto" disabled={!canSend} type="submit" aria-label="Send">↑</button>
      </div>
    </form>
    <div className="mt-2 flex items-center gap-2">
      <button type="button" title={cwd} aria-label="Choose folder" onClick={() => setFolderOpen(true)}
        className="flex min-w-0 max-w-[52%] items-center gap-1.5 rounded-lg border border-line bg-surface px-2.5 py-1.5 text-xs text-muted hover:bg-selected hover:text-fg">
        <svg width="15" height="15" viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.3" aria-hidden="true" className="shrink-0">
          <path d="M1.5 4a1 1 0 0 1 1-1H6l1.5 2h6a1 1 0 0 1 1 1v6a1 1 0 0 1-1 1h-11a1 1 0 0 1-1-1Z" />
        </svg>
        <span className="truncate">{cwd ? shortPath(cwd, 2) : "Folder"}</span>
      </button>
      <NewSessionModel value={model} onChange={setModel} />
    </div>
    {folderOpen ? <Modal title="Choose folder" onClose={() => setFolderOpen(false)}><FolderPicker start={cwd} onPick={dir => { setCwd(dir); rememberCwd(dir); setFolderOpen(false); }} onCancel={() => setFolderOpen(false)} /></Modal> : null}
  </div>;
}
