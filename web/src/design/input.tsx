"use client";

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

export interface InputProps extends React.InputHTMLAttributes<HTMLInputElement>, Told {}

/** One line to write in. Its name always stands above it. */
export const Input = React.forwardRef<HTMLInputElement, InputProps>(function Input(
  { label, hint, mistake, asked, className, id, ...rest },
  ref,
) {
  const own = React.useId();
  const me = id ?? own;
  const below = [hint && `${me}-hint`, mistake && `${me}-mistake`].filter(Boolean).join(" ");
  return (
    <div className="lab">
      <label htmlFor={me} style={{ display: "block", fontWeight: 600, marginBottom: 8 }}>
        {label}
      </label>
      <input
        ref={ref}
        id={me}
        className={cn("inp", className)}
        aria-invalid={mistake ? true : undefined}
        aria-describedby={below || undefined}
        {...rest}
      />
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
});

export interface CodeInputProps extends Omit<InputProps, "value" | "onChange" | "maxLength"> {
  value: string;
  onValue: (figures: string) => void;
  /** The last figure is there: no button has to be pressed. */
  onFull?: (figures: string) => void;
  length?: number;
}

/** The figures from a mail, in one field: they can be pasted, also with a space in the middle, and the phone offers them by itself. */
export const CodeInput = React.forwardRef<HTMLInputElement, CodeInputProps>(function CodeInput(
  { value, onValue, onFull, length = 6, className, ...rest },
  ref,
) {
  return (
    <Input
      ref={ref}
      className={cn("code", className)}
      inputMode="numeric"
      autoComplete="one-time-code"
      value={value}
      onChange={(e) => {
        const figures = e.target.value.replace(/\D/g, "").slice(0, length);
        onValue(figures);
        if (figures.length === length && figures !== value) onFull?.(figures);
      }}
      {...rest}
    />
  );
});
