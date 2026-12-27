"use client";

import * as React from "react";

import { FocusedHeading } from "@/components/visitor-message";
import { Logo, Phone as Drawn, Still, type PhoneForm, type PhoneKind } from "@/design";

import { useMine, Way } from "./frame";

/** "25 seconds", "1½ minutes", as the number and its word. */
export function inWords(seconds: number): [string, string] {
  const s = Math.max(1, Math.ceil(seconds));
  if (s <= 90) return [String(s), s === 1 ? "second" : "seconds"];
  const halves = Math.round(s / 30);
  return [`${Math.floor(halves / 2)}${halves % 2 ? "½" : ""}`, "minutes"];
}

interface Props {
  /** Behind the number, or alone: "until My iPhone opens". */
  title: string;
  /** Undefined: nobody knows it, and then no number stands there. */
  seconds?: number;
  /** How much of it is over, from 0 to 1. */
  share?: number;
  steps: string[];
  /** The one that runs now. */
  at: number;
  note: React.ReactNode;
  warn?: React.ReactNode;
  kind?: PhoneKind;
  form?: PhoneForm;
  stop?: string;
  onStop?(): void;
}

/** A phone opens: the colour rises over the whole page, and is the bar that says how far it is. */
export function Rise({ title, seconds, share = 0, steps, at, note, warn, kind, form, stop = "Stop", onStop }: Props) {
  const { ready } = useMine();
  const number = seconds === undefined ? undefined : inWords(seconds);
  const full = Math.round(share * 1000) / 10;
  const layer = (up: boolean) => (
    <div className={up ? "rl up field night on" : "rl field night"} aria-hidden={up || undefined}>
      <div className="rt">
        {up ? (
          <span className="logo">
            <Logo />
          </span>
        ) : (
          <Way />
        )}
        {warn ? <p className="warn">{warn}</p> : null}
        {number ? (
          <p className="rn">
            <span className="num">{number[0]}</span> <span className="ru">{number[1]}</span>
          </p>
        ) : null}
        {up ? <p className="rh">{title}</p> : <FocusedHeading className="rh">{title}</FocusedHeading>}
        <ul className="steps">
          {steps.map((step, i) => (
            <li key={i} className={i < at ? "y" : i === at ? "z" : undefined}>
              <i aria-hidden="true" />
              {step}
              {up ? null : <span className="vh">{i < at ? ", done" : i === at ? ", now" : ""}</span>}
            </li>
          ))}
        </ul>
        <p className="note">{note}</p>
      </div>
    </div>
  );
  return (
    // Not from our server, which may draw no style of its own here: it does not know how far it is.
    <div className="rise" style={share ? ({ "--rise": `${full}%` } as React.CSSProperties) : undefined}>
      {layer(false)}
      {layer(true)}
      <div className="rp">
        <Drawn kind={kind} form={form} state="starts" />
      </div>
      {onStop ? (
        <Still ready={ready} className="rb row">
          <button type="button" className="btn w1" onClick={onStop}>
            {stop}
          </button>
        </Still>
      ) : null}
      <div role="progressbar" className="vh" aria-label="How far it is" aria-valuemin={0} aria-valuemax={100} aria-valuenow={Math.round(full)} aria-valuetext={number ? `about ${number.join(" ")}` : undefined} />
    </div>
  );
}
