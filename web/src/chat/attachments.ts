export type AttachmentKind = "image" | "audio" | "file";

export interface Attachment {
  kind: AttachmentKind;
  data: string;
  mimeType: string;
  name?: string;
}

export const MAX_ATTACHMENT_BYTES = 32 * 1024 * 1024;

const EXTENSION_TYPES: Record<string, string> = {
  pdf: "application/pdf",
  txt: "text/plain",
  md: "text/markdown",
  csv: "text/csv",
  json: "application/json",
  wav: "audio/wav",
  mp3: "audio/mpeg",
  png: "image/png",
  jpg: "image/jpeg",
  jpeg: "image/jpeg",
  gif: "image/gif",
  webp: "image/webp",
};

export function attachmentMimeType(file: { type: string; name: string }): string {
  if (file.type) return file.type;
  const extension = file.name.split(".").pop()?.toLowerCase() ?? "";
  return EXTENSION_TYPES[extension] ?? "application/octet-stream";
}

export function attachmentKind(mimeType: string): AttachmentKind {
  if (mimeType.startsWith("image/")) return "image";
  if (mimeType.startsWith("audio/")) return "audio";
  return "file";
}

/** Prompt `images` entries as the daemon reads them; only files carry a name. */
export function wireAttachments(attachments: Attachment[]) {
  return attachments.map((a) => ({
    type: a.kind,
    data: a.data,
    mimeType: a.mimeType,
    ...(a.kind === "file" && a.name ? { name: a.name } : {}),
  }));
}

export function attachmentLabel(a: Attachment): string {
  return a.name ?? (a.kind === "audio" ? "audio" : "file");
}
