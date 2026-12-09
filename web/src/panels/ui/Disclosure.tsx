import { useState, type ReactNode } from "react";

export function Disclosure({ label, storageKey, children, onChange }: { label: string; storageKey: string; children: ReactNode; onChange?: (open: boolean) => void }) {
  const [open, setOpen] = useState(() => localStorage.getItem(storageKey) === "true");
  return <details open={open} onToggle={(event) => { const next = event.currentTarget.open; setOpen(next); localStorage.setItem(storageKey, String(next)); onChange?.(next); }}><summary className="cursor-pointer py-2 text-sm text-muted">{label}</summary>{children}</details>;
}
