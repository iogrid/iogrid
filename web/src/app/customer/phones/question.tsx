"use client";

import * as React from "react";

import { Button } from "@/components/ui/button";

interface Props {
  title: string;
  yes: string;
  no: string;
  onYes(): void;
  children: React.ReactNode;
}

/** Asked before something goes that he may want to keep. */
export const Question = React.forwardRef<HTMLDialogElement, Props>(function Question({ title, yes, no, onYes, children }, ref) {
  const id = React.useId();
  const shut = (e: React.MouseEvent) => e.currentTarget.closest("dialog")!.close();
  return (
    <dialog ref={ref} aria-labelledby={id} className="m-auto max-w-sm rounded-lg border border-border bg-background p-6 text-foreground backdrop:bg-neutral-900/60">
      <h3 id={id} className="text-lg font-semibold">
        {title}
      </h3>
      <p className="mt-2 text-muted-foreground">{children}</p>
      <div className="mt-6 flex gap-2">
        <Button
          onClick={(e) => {
            shut(e);
            onYes();
          }}
        >
          {yes}
        </Button>
        <Button variant="secondary" onClick={shut}>
          {no}
        </Button>
      </div>
    </dialog>
  );
});
