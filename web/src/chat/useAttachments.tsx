import { useRef, useState } from "react";
import { toast } from "../panels/toasts";
import { MAX_ATTACHMENT_BYTES, attachmentKind, attachmentLabel, attachmentMimeType, type Attachment } from "./attachments";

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

export function useAttachments(disabled = false) {
  const [attachments, setAttachments] = useState<Attachment[]>([]);
  const [dragging, setDragging] = useState(false);
  const [pending, setPending] = useState(0);
  const fileInput = useRef<HTMLInputElement>(null);

  const addFiles = async (files: FileList) => {
    if (disabled) return;
    const picked = [...files].filter(file => file.size <= MAX_ATTACHMENT_BYTES);
    if (picked.length < files.length) toast.error("Attachments larger than 32 MB were skipped");
    if (!picked.length) return;
    setPending(n => n + 1);
    try {
      const loaded = await Promise.all(picked.map(readAttachment));
      setAttachments(prev => [...prev, ...loaded]);
    } catch {
      toast.error("Could not read the attachment");
    } finally {
      setPending(n => n - 1);
    }
  };

  const dropHandlers = {
    onDragOver(e: React.DragEvent) { e.preventDefault(); setDragging(!disabled); },
    onDragLeave() { setDragging(false); },
    onDrop(e: React.DragEvent) { e.preventDefault(); setDragging(false); void addFiles(e.dataTransfer.files); },
  };
  const onPaste = (e: React.ClipboardEvent) => {
    if (e.clipboardData.files.length) { e.preventDefault(); void addFiles(e.clipboardData.files); }
  };

  const picker = <>
    <input ref={fileInput} type="file" multiple hidden onChange={(e) => { if (e.target.files) void addFiles(e.target.files); e.target.value = ""; }} />
    <button type="button" disabled={disabled} className="bh-btn !border-transparent !bg-transparent px-2" aria-label="Attach file" title="Attach an image, PDF, audio or other file" onClick={() => fileInput.current?.click()}>📎</button>
    {pending > 0 && <span role="status" className="text-xs text-muted">Reading files…</span>}
  </>;
  const previews = attachments.length ? (
    <div className="flex max-h-44 flex-wrap gap-2 overflow-auto px-3 py-2">
      {attachments.map((image, i) => (
        <div key={i} className="group relative">
          {image.kind === "image" ? (
            <img src={`data:${image.mimeType};base64,${image.data}`} alt={image.name ?? "attachment"} className="h-16 w-16 rounded-lg border border-line object-cover" />
          ) : (
            <div className="flex h-16 w-28 flex-col justify-center gap-0.5 rounded-lg border border-line px-2 text-[11px]" title={attachmentLabel(image)}>
              <span className="text-dim">{image.kind === "audio" ? "audio" : image.mimeType === "application/pdf" ? "PDF" : "file"}</span>
              <span className="truncate">{attachmentLabel(image)}</span>
            </div>
          )}
          <button type="button" disabled={disabled} aria-label="Remove attachment" className="absolute -right-1.5 -top-1.5 grid h-5 w-5 place-items-center rounded-full bg-error text-[11px] text-white" onClick={() => setAttachments(attachments.filter((_, j) => j !== i))}>×</button>
        </div>
      ))}
    </div>
  ) : null;
  return { attachments, setAttachments, reading: pending > 0, dragging, dropHandlers, onPaste, picker, previews };
}
