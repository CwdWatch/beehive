import { useState, type ReactNode } from "react";

type Save = (operation: Promise<unknown>) => void;

export function SettingRow({ label, hint, children }: { label: ReactNode; hint?: string; children: ReactNode | ((save: Save) => ReactNode) }) {
  const [saved, setSaved] = useState(false);
  const [error, setError] = useState("");
  const save: Save = (operation) => {
    setSaved(false);
    setError("");
    void operation.then(() => {
      setSaved(true);
      window.setTimeout(() => setSaved(false), 1500);
    }, (reason) => setError(reason instanceof Error ? reason.message : String(reason)));
  };
  return <div className="py-1 text-sm" title={hint}>
    <div className="flex min-h-8 items-center justify-between gap-4"><div className="min-w-0">{label}</div><div className="flex shrink-0 items-center gap-2">{saved ? <span className="text-xs text-dim">Saved ✓</span> : null}{typeof children === "function" ? children(save) : children}</div></div>
    {error ? <div className="text-xs text-error">{error}</div> : null}
  </div>;
}
