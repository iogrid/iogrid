"use client";

/* From web/src/design/input.tsx, with a field for more than one line. */

import * as React from "react";

import { cn } from "@/lib/utils";

interface Told {
  label: React.ReactNode;
  /** One line below, in the quiet colour. */
  hint?: React.ReactNode;
  /** What is wrong, in one sentence. */
  mistake?: React.ReactNode;
  /** How often somebody has pressed the button with a mistake: each time it is said anew, and it stands out. */
  asked?: number;
}

/** A name above, what one writes in, and below it what helps or what is wrong. */
function Around({ me, label, hint, mistake, asked, children }: Told & { me: string; children: React.ReactNode }) {
  return (
    <div className="lab">
      <label htmlFor={me} style={{ display: "block", fontWeight: 600, marginBottom: 8 }}>
        {label}
      </label>
      {children}
      {hint ? (
        <p id={`${me}-hint`} className="small soft" style={{ marginTop: 8 }}>
          {hint}
        </p>
      ) : null}
      {mistake ? (
        <p key={asked} id={`${me}-mistake`} className="mistake" role="alert" data-asked={asked || undefined}>
          {mistake}
        </p>
      ) : null}
    </div>
  );
}

const told = (me: string, { hint, mistake }: Told) => ({
  id: me,
  "aria-invalid": mistake ? (true as const) : undefined,
  "aria-describedby": [hint && `${me}-hint`, mistake && `${me}-mistake`].filter(Boolean).join(" ") || undefined,
});

export interface InputProps extends React.InputHTMLAttributes<HTMLInputElement>, Told {}

/** One line to write in. Its name always stands above it. */
export const Input = React.forwardRef<HTMLInputElement, InputProps>(function Input(
  { label, hint, mistake, asked, className, id, ...rest },
  ref,
) {
  const own = React.useId();
  const words = { label, hint, mistake, asked };
  return (
    <Around me={id ?? own} {...words}>
      <input ref={ref} className={cn("inp", className)} {...told(id ?? own, words)} {...rest} />
    </Around>
  );
});

export interface SentenceProps extends React.TextareaHTMLAttributes<HTMLTextAreaElement>, Told {}

/** A sentence for a person or for our record. */
export const Sentence = React.forwardRef<HTMLTextAreaElement, SentenceProps>(function Sentence(
  { label, hint, mistake, asked, className, id, ...rest },
  ref,
) {
  const own = React.useId();
  const words = { label, hint, mistake, asked };
  return (
    <Around me={id ?? own} {...words}>
      <textarea ref={ref} rows={2} className={cn("inp", className)} {...told(id ?? own, words)} {...rest} />
    </Around>
  );
});
