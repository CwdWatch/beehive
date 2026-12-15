import { useState } from "react";
import { createPortal } from "react-dom";
import { rest, type HarnessEntry } from "./api";
import { errorText, toast } from "./toasts";
import { useAsync } from "./useAsync";
import { Modal } from "./ui/Modal";
import { ConfirmButton, Empty, ErrorLine, SearchInput, Spinner, Tabs } from "./ui/bits";

const tabs = [{ id: "system", label: "System prompts" }, { id: "notes", label: "Harness notes" }] as const;
type Scope = (typeof tabs)[number]["id"];
type Prompt = { id: string; title: string; content: string; note?: HarnessEntry };

async function loadPrompts(scope: Scope): Promise<Prompt[]> {
  if (scope === "system") return (await rest.settings()).globalSystemPrompts ?? [];
  const { entries } = await rest.harness();
  return entries.filter(e => e.kind === "prompt" && e.scope === "global" && e.id !== "base_system_prompt")
    .map(note => ({ id: note.id, title: note.title ?? note.id, content: note.content ?? "", note }));
}

export function GlobalPromptsButton() {
  const [open, setOpen] = useState(false);
  return <>
    <button className="bh-btn" onClick={() => setOpen(true)}>Manage prompts</button>
    {open && createPortal(<GlobalPrompts onClose={() => setOpen(false)} />, document.body)}
  </>;
}

function GlobalPrompts({ onClose }: { onClose: () => void }) {
  const [scope, setScope] = useState<Scope>("system");
  const [query, setQuery] = useState("");
  const [draft, setDraft] = useState<Prompt>();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const data = useAsync(() => loadPrompts(scope), [scope]);
  const prompts = data.data ?? [];
  const original = prompts.find(p => p.id === draft?.id);
  const dirty = draft && (draft.title !== (original?.title ?? "") || draft.content !== (original?.content ?? ""));
  const matches = prompts.filter(p => `${p.title} ${p.content}`.toLowerCase().includes(query.trim().toLowerCase()));
  const system = scope === "system";
  const noun = system ? "prompt" : "note";
  const description = system
    ? "Included in full, in the order shown, when a session loads. Changes don’t affect running sessions."
    : "Shared notes from /harness. Beehive selects and summarizes relevant notes for each session.";

  const back = () => {
    if (busy || (dirty && !window.confirm("Discard unsaved changes?"))) return;
    setError("");
    setDraft(undefined);
  };
  const commit = async (remove = false) => {
    if (!draft || busy) return;
    setBusy(true);
    setError("");
    const title = draft.title.trim();
    const content = draft.content;
    try {
      if (system) {
        const latest = await loadPrompts(scope);
        if (JSON.stringify(latest) !== JSON.stringify(prompts)) {
          throw new Error("Prompts changed in another window. Copy your changes, then reopen the editor.");
        }
        const saved = { id: draft.id || crypto.randomUUID(), title, content };
        const next = remove ? prompts.filter(p => p.id !== draft.id)
          : original ? prompts.map(p => p.id === draft.id ? saved : p) : [...prompts, saved];
        await rest.saveSettings({ globalSystemPrompts: next });
      } else if (remove && draft.note) {
        await rest.deleteHarness(draft.note);
      } else {
        await rest.saveGlobalNote({ title, content, id: draft.note?.id, version: draft.note?.version });
      }
      setDraft(undefined);
      setQuery("");
      data.reload();
      toast.success(`Global ${noun} ${remove ? "deleted" : "saved"}`);
    } catch (reason) {
      setError(errorText(reason));
    } finally {
      setBusy(false);
    }
  };

  return <Modal title="Global system prompts" size="lg" onClose={draft ? back : onClose}
    footer={draft && <>
      {original && <ConfirmButton key={original.id} className="mr-auto" label="Delete" confirmLabel={`Delete ${noun}?`} disabled={busy} onConfirm={() => void commit(true)} />}
      <button className="bh-btn" disabled={busy} onClick={back}>Cancel</button>
      <button className="bh-btn bh-btn-primary" disabled={busy || !dirty || !draft.title.trim() || !draft.content.trim()} onClick={() => void commit()}>Save {noun}</button>
    </>}>
    <div className="flex flex-col gap-3">
      {!draft && <Tabs tabs={tabs} active={scope} onChange={tab => { setScope(tab); setQuery(""); }} />}
      <p className="text-xs leading-relaxed text-muted">{description}</p>
      {draft ? <>
        <label className="grid gap-1 text-sm">Title
          <input autoFocus className="bh-input" value={draft.title} disabled={busy} onChange={e => setDraft({ ...draft, title: e.target.value })} />
        </label>
        <label className="grid gap-1 text-sm">{system ? "Instructions" : "Note"}
          <textarea aria-label={system ? "Instructions" : "Note"} className="bh-input min-h-48! resize-y font-mono text-sm! leading-relaxed" rows={13} disabled={busy}
            value={draft.content} onChange={e => setDraft({ ...draft, content: e.target.value })} />
        </label>
        <ErrorLine>{error}</ErrorLine>
      </> : data.loading ? <Spinner label="Loading prompts" /> : data.error ? <>
        <ErrorLine>{data.error}</ErrorLine><button className="bh-btn self-start" onClick={data.reload}>Retry</button>
      </> : <>
        <div className="flex items-center gap-2">
          <div className="min-w-0 flex-1"><SearchInput value={query} onChange={setQuery} placeholder="Search titles and text…" label="Search prompts" /></div>
          <button className="bh-btn bh-btn-primary" onClick={() => setDraft({ id: "", title: "", content: "" })}>Add {noun}</button>
        </div>
        {matches.length === 0 && <Empty title={query ? "No matches" : `No global ${noun}s yet`} />}
        <div className="divide-y divide-line">
          {matches.map(p => <button key={p.id} className="group flex w-full items-center gap-3 rounded-lg px-2 py-3 text-left hover:bg-selected" onClick={() => setDraft(p)}>
            <span className="min-w-0 flex-1">
              <span className="block truncate text-sm font-medium">{p.title}</span>
              <span className="mt-1 block truncate text-xs text-muted">{p.content}</span>
            </span>
            <span className="text-xs text-muted group-hover:text-fg">Edit</span>
          </button>)}
        </div>
      </>}
    </div>
  </Modal>;
}
