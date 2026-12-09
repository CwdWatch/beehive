import type { ReactNode } from "react";
import { Modal } from "./Modal";

export function Sheet({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  return <Modal title={title} onClose={onClose} variant="drawer" size="sm">{children}</Modal>;
}
