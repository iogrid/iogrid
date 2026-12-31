"use client";

import * as React from "react";
import { toast } from "sonner";

import { In } from "@/design/small";
import { ApiError } from "@/lib/api";

/** What did not work. That somebody else has done it already is no mistake, and is not said like one. */
export function sayProblem(e: unknown, before = "") {
  const { message } = e as Error;
  if (e instanceof ApiError && e.code === "already_handled") toast.info(`Somebody has done it already: ${message}`);
  else toast.error(before + message);
}

/** Sends one thing at a time. */
export function useSend() {
  const [busy, setBusy] = React.useState(false);
  /** Whether it worked; otherwise it says why not. */
  const send = async (call: () => Promise<unknown>, before?: string): Promise<boolean> => {
    setBusy(true);
    try {
      await call();
      return true;
    } catch (e) {
      sayProblem(e, before);
      return false;
    } finally {
      setBusy(false);
    }
  };
  return { busy, send };
}

/** A sentence that has to be there, and is asked for when the button is pressed without it. */
export function useReason() {
  const [text, setText] = React.useState("");
  const [missing, setMissing] = React.useState(0);
  const ref = React.useRef<HTMLTextAreaElement>(null);
  return {
    text: text.trim(),
    there: () => {
      if (text.trim()) return true;
      setMissing((n) => n + 1);
      ref.current?.focus();
      return false;
    },
    field: {
      ref,
      maxLength: 300,
      value: text,
      onChange: (e: React.ChangeEvent<HTMLTextAreaElement>) => {
        setText(e.target.value);
        setMissing(0);
      },
      asked: missing,
      mistake: missing ? "Write it down first." : undefined,
    },
  };
}

/**
 * What was done, in one line. When it was done here (`mine`), it takes the place that the keys had: their button is gone.
 */
export function Done({ mine = true, children }: { mine?: boolean; children: React.ReactNode }) {
  const ref = React.useRef<HTMLDivElement>(null);
  React.useEffect(() => {
    if (!mine) return;
    if (!document.activeElement || document.activeElement === document.body) ref.current?.focus({ preventScroll: true });
  }, [mine]);
  return (
    <div ref={ref} className="key done" role="status" tabIndex={-1}>
      <In />
      <div>{children}</div>
    </div>
  );
}
