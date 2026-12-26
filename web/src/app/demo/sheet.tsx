"use client";

import * as React from "react";
import { X } from "lucide-react";

import { cn } from "@/lib/utils";

export const press = "rounded-lg outline-none hover:bg-muted active:bg-muted focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring";

interface SheetProps {
  title: string;
  /** Below the title. */
  under?: React.ReactNode;
  /** What the button that closes it is called. */
  close: string;
  /**
   * Always in view, but where that would hide the rest: a small window on a computer, where the
   * browser enlarges the page too, is hardly higher than this alone.
   */
  foot?: React.ReactNode;
  onClose?(): void;
  children: React.ReactNode;
}

/** A sheet from below, over all that the phone shows. */
export const Sheet = React.forwardRef<HTMLDialogElement, SheetProps>(function Sheet({ title, under, close, foot, onClose, children }, ref) {
  const own = React.useRef<HTMLDialogElement>(null);
  React.useImperativeHandle(ref, () => own.current!, []);
  const id = React.useId();
  return (
    <dialog
      ref={own}
      aria-labelledby={id}
      // Beside the sheet is the dialog itself.
      onClick={(e) => e.target === e.currentTarget && own.current!.close()}
      onClose={onClose}
      className="mx-auto mb-0 mt-auto max-h-[88dvh] w-full max-w-md overflow-y-auto overscroll-contain rounded-t-2xl border border-b-0 border-border bg-background p-0 text-foreground backdrop:bg-neutral-900/50"
    >
      <div className="px-3 pt-3">
        <div className="flex items-start justify-between gap-3 pl-3">
          <div className="min-w-0 py-1">
            <h2 id={id} className="truncate text-lg font-semibold tracking-tight">
              {title}
            </h2>
            {under}
          </div>
          <button type="button" aria-label={close} onClick={() => own.current!.close()} className={cn(press, "flex h-11 w-11 shrink-0 items-center justify-center")}>
            <X aria-hidden="true" className="h-5 w-5" />
          </button>
        </div>
        {children}
      </div>
      {foot && (
        <div className="bottom-0 border-t border-border bg-background px-6 pb-[max(0.75rem,env(safe-area-inset-bottom))] pt-3 [@media_(min-height:26rem),(pointer:coarse)]:sticky">{foot}</div>
      )}
    </dialog>
  );
});
