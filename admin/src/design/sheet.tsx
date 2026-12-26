"use client";

/* `Sheet` of web/src/design/sheet.tsx: whoever changes one changes the other. */

import * as React from "react";

import { useSettled } from "@/lib/use-settled";

import { Still } from "./still";

export interface SheetProps {
  open: boolean;
  /** The question, as its heading. */
  title: string;
  onClose: () => void;
  children: React.ReactNode;
}

/**
 * One question over the page. The safe answer is the full button. Escape and a press beside it close it. No press
 * answers it before it has stood there for a moment: whoever presses a button twice has not read it.
 */
export function Sheet({ open, title, onClose, children }: SheetProps) {
  const ref = React.useRef<HTMLDialogElement>(null);
  const id = React.useId();
  const ready = useSettled(open);
  React.useEffect(() => {
    const sheet = ref.current;
    if (!sheet) return;
    if (open && !sheet.open) {
      if (typeof sheet.showModal === "function") sheet.showModal();
      else sheet.setAttribute("open", "");
    }
    if (!open && sheet.open) {
      if (typeof sheet.close === "function") sheet.close();
      else sheet.removeAttribute("open");
    }
  }, [open]);
  return (
    <dialog
      ref={ref}
      className="sheet"
      aria-labelledby={id}
      onClose={onClose}
      onClick={(e) => {
        if (e.target === ref.current && ready) onClose();
      }}
    >
      {open ? (
        <>
          <h2 id={id}>{title}</h2>
          <Still ready={ready}>{children}</Still>
        </>
      ) : null}
    </dialog>
  );
}
