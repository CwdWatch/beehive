import type { ReactNode } from "react";

export function Chip({ children, onClick, title }: { children: ReactNode; onClick: () => void; title?: string }) {
  return <button type="button" title={title} onClick={onClick} className="rounded-md px-2 py-1 text-xs text-dim hover:bg-selected hover:text-fg">{children}</button>;
}
