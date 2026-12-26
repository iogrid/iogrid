"use client";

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

const Say = React.createContext<(line: string) => void>(() => {});

/** Says one line at the bottom of the page, for whoever has done something: `const say = useSay()`. */
export const useSay = () => React.useContext(Say);

/** The place for that line. It stands for 4.8 seconds, and never over the bar. */
export function Said({ children }: { children: React.ReactNode }) {
  const [line, setLine] = React.useState({ text: "", n: 0 });
  const say = React.useCallback((text: string) => setLine(({ n }) => ({ text, n: n + 1 })), []);
  React.useEffect(() => {
    if (!line.text) return;
    const timer = setTimeout(() => setLine(({ n }) => ({ text: "", n })), 4800);
    return () => clearTimeout(timer);
  }, [line]);
  return (
    <Say.Provider value={say}>
      {children}
      <div className="io">
        <div className="said" role="status">
          {line.text}
        </div>
      </div>
    </Say.Provider>
  );
}
