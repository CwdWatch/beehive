import { describe, expect, it } from "vitest";
import { attachmentKind, attachmentMimeType, wireAttachments } from "./attachments";

describe("composer attachments", () => {
  it("classifies images, audio and other files by MIME type", () => {
    expect(attachmentKind("image/png")).toBe("image");
    expect(attachmentKind("audio/wav")).toBe("audio");
    expect(attachmentKind("application/pdf")).toBe("file");
    expect(attachmentKind("text/plain")).toBe("file");
  });

  it("falls back to the extension when the browser gives no type", () => {
    expect(attachmentMimeType({ type: "", name: "Report.PDF" })).toBe("application/pdf");
    expect(attachmentMimeType({ type: "", name: "clip.mp3" })).toBe("audio/mpeg");
    expect(attachmentMimeType({ type: "", name: "blob" })).toBe("application/octet-stream");
    expect(attachmentMimeType({ type: "audio/wav", name: "x" })).toBe("audio/wav");
  });

  it("sends each kind in the prompt images payload", () => {
    expect(
      wireAttachments([
        { kind: "image", data: "a", mimeType: "image/png", name: "p.png" },
        { kind: "file", data: "b", mimeType: "application/pdf", name: "a.pdf" },
        { kind: "audio", data: "c", mimeType: "audio/wav", name: "s.wav" },
      ]),
    ).toEqual([
      { type: "image", data: "a", mimeType: "image/png" },
      { type: "file", data: "b", mimeType: "application/pdf", name: "a.pdf" },
      { type: "audio", data: "c", mimeType: "audio/wav" },
    ]);
  });
});
