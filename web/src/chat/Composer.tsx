import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { rest } from "../panels/api";
import { BUILTIN_COMMANDS, filterCommands, parseBang, pathTokenAt, skillSourceTag, spellPathToken, type SlashCommand } from "./model";
import { abort, abortBash, runBash, sendPrompt, toast, useChat, type SendMode } from "./store";
import { MAX_ATTACHMENT_BYTES, attachmentKind, attachmentLabel, attachmentMimeType, type Attachment } from "./attachments";
import { runSlash } from "./slash";
import { loadKeybindings, matches } from "../app/keybindings";

const HISTORY_KEY = "bh:prompt-history";
const stashKey = (id: string) => `bh:stash:${id}`;

const loadHistory = (): string[] => {
  try {
    return JSON.parse(localStorage.getItem(HISTORY_KEY) ?? "[]");
  } catch {
    return [];
  }
};
const pushHistory = (text: string) => {
  const history = loadHistory().filter((h) => h !== text);
  history.push(text);
  localStorage.setItem(HISTORY_KEY, JSON.stringify(history.slice(-100)));
};

const readAttachment = (file: File): Promise<Attachment> =>
  new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onerror = () => reject(reader.error);
    reader.onload = () => {
      const url = String(reader.result);
      const mimeType = attachmentMimeType(file);
      resolve({ kind: attachmentKind(mimeType), data: url.slice(url.indexOf(",") + 1), mimeType, name: file.name });
    };
    reader.readAsDataURL(file);
  });

interface Suggestion {
  label: string;
  detail?: string;
  insert: string;
  /** Range of the draft replaced by `insert`. */
  from: number;
  to: number;
}

export function Composer() {
  const activeSessionId = useChat((s) => s.activeSessionId);
  const state = useChat((s) => s.data.state);
  const commands = useChat((s) => s.commands);
  const insert = useChat((s) => s.composerInsert);
  const [text, setText] = useState("");
  const [images, setImages] = useState<Attachment[]>([]);
  const [caret, setCaret] = useState(0);
  const [suggestions, setSuggestions] = useState<Suggestion[]>([]);
  const [selected, setSelected] = useState(0);
  const [dismissed, setDismissed] = useState(false);
  const [dragging, setDragging] = useState(false);
  const area = useRef<HTMLTextAreaElement>(null);
  const fileInput = useRef<HTMLInputElement>(null);
  const historyIndex = useRef<number | null>(null);
  useEffect(() => { void loadKeybindings(); }, []);
  const draftBeforeHistory = useRef("");
  const streaming = !!state.isStreaming;
  const bash = parseBang(text) ?? (text.trimStart().startsWith("!") ? { command: "", excludeFromContext: false } : null);

  const setDraft = useCallback((value: string, moveCaret = true) => {
    setText(value);
    setDismissed(false);
    if (moveCaret) requestAnimationFrame(() => {
      area.current?.setSelectionRange(value.length, value.length);
      setCaret(value.length);
    });
  }, []);

  // Take the pending insert once and clear it: left in the store, every later mount of the
  // composer (any agent) would put the old text back into the box.
  useEffect(() => {
    if (!insert) return;
    useChat.setState({ composerInsert: null });
    setDraft(text ? `${text}\n${insert.text}` : insert.text);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [insert?.nonce]);

  useEffect(() => {
    const el = area.current;
    if (!el) return;
    el.style.height = "auto";
    el.style.height = `${Math.min(el.scrollHeight, 260)}px`;
  }, [text]);

  useEffect(() => {
    const onFocus = () => area.current?.focus();
    window.addEventListener("bh:chat-focus", onFocus);
    onFocus();
    return () => window.removeEventListener("bh:chat-focus", onFocus);
  }, []);

  // Autocomplete: slash commands at the start of the draft, `@path` tokens anywhere.
  const skillCommands = useMemo<SlashCommand[]>(
    () => commands.filter((c) => c.source === "skill").map((c) => ({ name: String(c.name), description: String(c.description ?? "Skill"), argumentHint: "your request", kind: "session" as const, sourceTag: skillSourceTag(c.sourceInfo) })),
    [commands],
  );
  useEffect(() => {
    if (dismissed) return setSuggestions([]);
    const slash = /^\/([^\s]*)$/.exec(text.slice(0, caret));
    if (slash && caret === text.length) {
      const list = filterCommands([...BUILTIN_COMMANDS, ...skillCommands], slash[1]).slice(0, 8);
      setSuggestions(list.map((c) => ({ label: `/${c.name}`, detail: `${c.argumentHint ? c.argumentHint + " — " : ""}${c.description}${c.sourceTag ? ` #${c.sourceTag}` : ""}`, insert: `/${c.name}${c.argumentHint ? " " : ""}`, from: 0, to: text.length })));
      setSelected(0);
      return;
    }
    const token = pathTokenAt(text, caret);
    if (!token) return setSuggestions([]);
    let cancelled = false;
    const timer = window.setTimeout(async () => {
      try {
        const cwd = useChat.getState().data.state.cwd ?? "";
        const mode = token.query.includes("/") || token.query.startsWith(".") || token.query.startsWith("~") ? "prefix" : "search";
        const result = await rest.files(cwd, token.query, mode);
        if (cancelled) return;
        setSuggestions(result.entries.slice(0, 8).map(({ value }) => ({ label: value, insert: spellPathToken(value, token.quote), from: token.start, to: caret })));
        setSelected(0);
      } catch {
        if (!cancelled) setSuggestions([]);
      }
    }, 120);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [text, caret, dismissed, skillCommands]);

  const accept = (s: Suggestion) => {
    const next = text.slice(0, s.from) + s.insert + text.slice(s.to);
    setText(next);
    const pos = s.from + s.insert.length;
    requestAnimationFrame(() => {
      area.current?.focus();
      area.current?.setSelectionRange(pos, pos);
      setCaret(pos);
    });
  };

  const addFiles = async (files: FileList | File[]) => {
    const all = [...files];
    const picked = all.filter((f) => f.size <= MAX_ATTACHMENT_BYTES);
    if (picked.length < all.length) toast("Attachments larger than 32 MB were skipped", "error");
    if (!picked.length) return;
    try {
      const loaded = await Promise.all(picked.map(readAttachment));
      setImages((prev) => [...prev, ...loaded]);
    } catch {
      toast("Could not read the attachment", "error");
    }
  };

  const submit = async (mode: SendMode) => {
    const value = text.trim();
    if (!value && !images.length) return;
    const attached = images;
    setText("");
    setImages([]);
    historyIndex.current = null;
    const restore = () => {
      setText(value);
      setImages(attached);
    };
    const bangCommand = parseBang(value);
    if (bangCommand) {
      pushHistory(value);
      await runBash(bangCommand.command, bangCommand.excludeFromContext);
      return;
    }
    if (value.startsWith("/") && !attached.length && (await runSlash(value, mode))) {
      pushHistory(value);
      return;
    }
    pushHistory(value);
    if (!(await sendPrompt(value, mode, attached))) restore();
    else window.dispatchEvent(new Event("bh:chat-follow"));
  };

  const browseHistory = (direction: -1 | 1): boolean => {
    const history = loadHistory();
    if (!history.length) return false;
    if (historyIndex.current === null) {
      if (direction === 1) return false;
      draftBeforeHistory.current = text;
      historyIndex.current = history.length;
    }
    const next = historyIndex.current + direction;
    if (next < 0) return true;
    if (next >= history.length) {
      historyIndex.current = null;
      setDraft(draftBeforeHistory.current);
      return true;
    }
    historyIndex.current = next;
    setDraft(history[next]);
    return true;
  };

  const stash = () => {
    if (!activeSessionId) return;
    const key = stashKey(activeSessionId);
    const saved = localStorage.getItem(key);
    if (text.trim()) {
      localStorage.setItem(key, text);
      setText("");
      toast("Draft stashed — Ctrl+S restores it");
    } else if (saved !== null) {
      localStorage.removeItem(key);
      setDraft(saved);
    }
  };

  const onKeyDown = (event: React.KeyboardEvent<HTMLTextAreaElement>) => {
    const open = suggestions.length > 0;
    if (open) {
      if (event.key === "ArrowDown") { event.preventDefault(); return setSelected((selected + 1) % suggestions.length); }
      if (event.key === "ArrowUp") { event.preventDefault(); return setSelected((selected - 1 + suggestions.length) % suggestions.length); }
      if (event.key === "Tab" || (event.key === "Enter" && !event.shiftKey && !event.altKey && suggestions[selected].insert !== text)) {
        event.preventDefault();
        return accept(suggestions[selected]);
      }
      if (event.key === "Escape") { event.preventDefault(); return setDismissed(true); }
    }
    if (matches(event.nativeEvent, "app.message.followUp")) { event.preventDefault(); return void submit("followUp"); }
    if (event.key === "Enter" && !event.nativeEvent.isComposing) {
      if (event.altKey || event.ctrlKey || event.metaKey) { event.preventDefault(); return void submit("followUp"); }
      if (!event.shiftKey) { event.preventDefault(); return void submit("steer"); }
    }
    if (event.key === "Escape") {
      if (bash && state.isBashRunning) return void abortBash();
      if (streaming) return void abort();
      if (text || images.length) { setText(""); setImages([]); }
      return;
    }
    if (matches(event.nativeEvent, "app.prompt.stash")) { event.preventDefault(); return stash(); }
    if (event.key === "ArrowUp" && !event.shiftKey && !event.altKey && (text === "" || historyIndex.current !== null) && area.current?.selectionStart === 0 && browseHistory(-1)) return event.preventDefault();
    if (event.key === "ArrowDown" && !event.shiftKey && !event.altKey && historyIndex.current !== null && browseHistory(1)) return event.preventDefault();
    if (event.key === "c" && event.ctrlKey && streaming && area.current?.selectionStart === area.current?.selectionEnd) { event.preventDefault(); void abort(); }
  };

  const border = bash ? "border-success/60" : dragging ? "border-primary" : "border-line";
  return (
    <div className="bh-composer border-t border-line bg-surface px-2 pb-1.5 pt-1.5">
      <div className="w-full">
        <div
          className={`bh-composer-box bh-glow relative rounded border bg-panel transition-colors ${border}`}
          onDragOver={(e) => { e.preventDefault(); setDragging(true); }}
          onDragLeave={() => setDragging(false)}
          onDrop={(e) => { e.preventDefault(); setDragging(false); void addFiles(e.dataTransfer.files); }}
        >
          {suggestions.length ? (
            <ul role="listbox" className="absolute inset-x-0 bottom-full z-20 mb-2 max-h-72 overflow-auto rounded border border-line bg-surface p-0.5 shadow-xl">
              {suggestions.map((s, i) => (
                <li key={s.label} role="option" aria-selected={i === selected}>
                  <button type="button" className={`flex w-full items-baseline gap-3 rounded px-2 py-0.5 text-left text-[12px] ${i === selected ? "bg-selected" : ""}`} onMouseEnter={() => setSelected(i)} onMouseDown={(e) => { e.preventDefault(); accept(s); }}>
                    <span className="font-mono text-primary">{s.label}</span>
                    {s.detail ? <span className="truncate text-xs text-dim">{s.detail}</span> : null}
                  </button>
                </li>
              ))}
            </ul>
          ) : null}
          {images.length ? (
            <div className="flex flex-wrap gap-2 px-3 pt-3">
              {images.map((image, i) => (
                <div key={i} className="group relative">
                  {image.kind === "image" ? (
                    <img src={`data:${image.mimeType};base64,${image.data}`} alt={image.name ?? "attachment"} className="h-16 w-16 rounded-lg border border-line object-cover" />
                  ) : (
                    <div className="flex h-16 w-28 flex-col justify-center gap-0.5 rounded-lg border border-line px-2 text-[11px]" title={attachmentLabel(image)}>
                      <span className="text-dim">{image.kind === "audio" ? "audio" : image.mimeType === "application/pdf" ? "PDF" : "file"}</span>
                      <span className="truncate">{attachmentLabel(image)}</span>
                    </div>
                  )}
                  <button type="button" aria-label="Remove attachment" className="absolute -right-1.5 -top-1.5 grid h-5 w-5 place-items-center rounded-full bg-error text-[11px] text-white" onClick={() => setImages(images.filter((_, j) => j !== i))}>×</button>
                </div>
              ))}
            </div>
          ) : null}
          <div className="flex items-end gap-1 p-1">
            {bash ? <span className="mb-1.5 ml-1 font-mono text-success" title={bash.excludeFromContext ? "Output excluded from context" : "Output joins the context"}>{bash.excludeFromContext ? "!!" : "!"}</span> : null}
            <input ref={fileInput} type="file" multiple hidden onChange={(e) => { if (e.target.files) void addFiles(e.target.files); e.target.value = ""; }} />
            <button type="button" className="bh-btn !border-transparent !bg-transparent px-2" aria-label="Attach file" title="Attach an image, PDF, audio or other file" onClick={() => fileInput.current?.click()}>📎</button>
            <textarea
              ref={area}
              value={text}
              rows={1}
              aria-label="Message"
              placeholder={streaming ? "Steer…" : "Message…"}
              title="Use / for commands, @ for files, or ! for shell. Alt+Enter queues."
              className="max-h-64 min-h-[1.75rem] flex-1 resize-none bg-transparent px-2 py-2.5 font-mono text-[13px] leading-5 outline-none transition-[min-height] duration-200 ease-out focus:min-h-12 placeholder:text-dim focus-visible:!outline-none"
              onChange={(e) => { setText(e.target.value); setCaret(e.target.selectionStart); setDismissed(false); if (historyIndex.current !== null && e.target.value !== loadHistory()[historyIndex.current]) historyIndex.current = null; }}
              onSelect={(e) => setCaret(e.currentTarget.selectionStart)}
              onKeyDown={onKeyDown}
              onPaste={(e) => {
                const files = [...e.clipboardData.files];
                if (files.length) { e.preventDefault(); void addFiles(files); }
              }}
            />
            {streaming ? (
              <button type="button" className="bh-btn" aria-label="Stop" title="Stop (Esc). Enter steers; Alt+Enter queues." onClick={() => void abort()}>■</button>
            ) : (
              <button type="button" className="bh-btn bh-btn-primary" disabled={!text.trim() && !images.length} onClick={() => void submit("steer")} aria-label="Send" title="Send">↑</button>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
