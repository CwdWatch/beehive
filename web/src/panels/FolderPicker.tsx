import { useEffect, useRef, useState } from "react";
import { IconClock, IconUp } from "../app/icons";
import { recentCwds } from "../app/newSession";
import { rest } from "./api";
import { errorText } from "./toasts";

type FolderQuery = { dir: string; draft?: string };
type Listing = { dir: string; folders: string[] } | { error: string };

function folderName(path: string) {
  const separator = /^[A-Za-z]:\\/.test(path) ? "\\" : "/";
  return path.split(separator).filter(Boolean).at(-1) ?? path;
}

function breadcrumbs(dir: string) {
  const drive = dir.match(/^[A-Za-z]:[\\/]/)?.[0];
  const root = drive ?? (dir.startsWith("/") ? "/" : "");
  const separator = drive?.[2] ?? "/";
  const parts = dir.slice(root.length).split(separator).filter(Boolean);
  const crumbs = root ? [{ name: root, path: root }] : [];
  for (let i = 0; i < parts.length; i++) {
    crumbs.push({ name: parts[i], path: root + parts.slice(0, i + 1).join(separator) });
  }
  return crumbs;
}

/** Browse directories or type a path for prefix completions. Only confirmed directories can be picked. */
export function FolderPicker({ start, onPick, onCancel }: { start: string; onPick: (dir: string) => void; onCancel: () => void }) {
  const [recent] = useState(recentCwds);
  const [location, setLocation] = useState<FolderQuery>({ dir: start || recent[0] || "/" });
  const [listing, setListing] = useState<Listing>();
  const editing = location.draft !== undefined;
  const dir = !editing && listing && "dir" in listing ? listing.dir : location.dir;
  const path = location.draft ?? dir;
  const crumbs = breadcrumbs(dir);
  const parent = crumbs.at(-2)?.path;
  const trail = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (trail.current) trail.current.scrollLeft = trail.current.scrollWidth;
  }, [dir]);

  useEffect(() => {
    let live = true;
    const load = async () => {
      const home = location.dir === "~" || location.dir.startsWith("~/");
      const prefix = location.draft ?? (home ? `${location.dir}/` : "");
      try {
        const result = await rest.files(location.dir, prefix);
        const folders = result.entries.filter((entry) => entry.isDir).map((entry) => entry.path);
        if (live) setListing({ dir: result.dir, folders });
      } catch (reason) {
        if (live) setListing({ error: errorText(reason) });
      }
    };
    let timer: number | undefined;
    if (editing) timer = window.setTimeout(load, 150);
    else void load();
    return () => { live = false; window.clearTimeout(timer); };
  }, [location, editing]);

  function navigate(next: FolderQuery) {
    setListing(undefined);
    setLocation(next);
  }

  function go() {
    if (!path) return;
    const relative = editing && !/^(?:\/|~(?:\/|$)|[A-Za-z]:[\\/])/.test(path);
    navigate({ dir: relative ? `${dir}/${path}` : path });
  }

  return (
    <div className="bh-card min-w-0 text-xs">
      <div className="flex gap-2 p-2">
        <input className="bh-input min-w-0 font-mono" data-autofocus aria-label="Folder path" placeholder="Type a folder path"
          value={path} spellCheck={false} autoComplete="off" onFocus={(event) => event.currentTarget.select()}
          onChange={(event) => navigate({ dir, draft: event.target.value })}
          onKeyDown={(event) => {
            if (event.nativeEvent.isComposing) return;
            if (event.key === "Enter") {
              event.preventDefault();
              event.stopPropagation();
              go();
            } else if (editing && event.key === "Escape") {
              event.stopPropagation();
              navigate({ dir });
            }
          }} />
        <button type="button" className="bh-btn" disabled={!path} onClick={go}>Go</button>
      </div>
      {recent.length > 0 && (
        <div className="flex items-center gap-1 overflow-x-auto px-2 pb-2 text-muted">
          <span className="mr-1 flex shrink-0 items-center gap-1"><IconClock />Recent</span>
          {recent.map((path) => (
            <button key={path} type="button" className="max-w-40 shrink-0 truncate rounded-md border border-line bg-panel px-2 py-1 hover:bg-selected hover:text-fg"
              title={path} aria-label={path} onClick={() => navigate({ dir: path })}>{folderName(path)}</button>
          ))}
        </div>
      )}
      <nav aria-label="Folder breadcrumbs" className="flex items-center gap-1 border-y border-line bg-panel px-2">
        <button type="button" className="bh-ghost shrink-0 p-1!" aria-label="Up one folder" title="Up one folder" disabled={!parent} onClick={() => parent && navigate({ dir: parent })}><IconUp /></button>
        <div ref={trail} className="flex min-w-0 items-center gap-1 overflow-x-auto py-1 font-mono">
          {crumbs.map(({ name, path }, index) => (
            <span key={path} className="flex shrink-0 items-center gap-1">
              {index > 0 && <span aria-hidden="true" className="text-dim">›</span>}
              <button type="button" className="max-w-44 truncate rounded px-1 py-1 text-muted hover:bg-selected hover:text-fg aria-[current=location]:text-primary"
                aria-current={index === crumbs.length - 1 ? "location" : undefined} title={path} onClick={() => navigate({ dir: path })}>{name}</button>
            </span>
          ))}
        </div>
      </nav>
      <div key={dir} className="h-56 max-h-[32vh] overflow-y-auto p-1" aria-busy={!listing}>
        {!listing ? <p className="flex items-center justify-center gap-2 p-4 text-muted" role="status"><span className="bh-spin" />Loading folders…</p>
          : "error" in listing ? <p role="alert" className="break-words p-3 text-error">{listing.error}</p>
          : !listing.folders.length ? <p className="p-4 text-center text-muted">{editing ? "No matching folders" : "No subfolders"}</p>
          : listing.folders.map((path) => (
            <button type="button" key={path} title={path} onClick={() => navigate({ dir: path })}
              className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 hover:bg-selected focus-visible:bg-selected">
              <svg className="shrink-0 text-primary" width="16" height="16" viewBox="0 0 16 16" fill="var(--bh-primaryMuted)" stroke="currentColor" strokeLinejoin="round" aria-hidden="true">
                <path d="M1.5 3h5l2 2h6v8h-13z" />
              </svg>
              <span className="min-w-0 flex-1 truncate text-left font-mono">{folderName(path)}</span>
              <span aria-hidden="true" className="text-dim">›</span>
            </button>
          ))}
      </div>
      <div className="flex flex-wrap justify-end gap-2 border-t border-line p-2">
        <button type="button" className="bh-btn" onClick={onCancel}>Cancel</button>
        <button type="button" className="bh-btn bh-btn-primary" disabled={editing || !listing || "error" in listing} onClick={() => onPick(dir)}>Use this folder</button>
      </div>
    </div>
  );
}
