"use client";

import * as React from "react";
import { Button } from "@/components/ui/button";

/** One request at a time, and why the last one did not work. */
export function useCall(call: () => Promise<unknown>, done: () => void) {
  const [busy, setBusy] = React.useState(false);
  const [failed, setFailed] = React.useState<string | null>(null);
  const run = async () => {
    setBusy(true);
    setFailed(null);
    try {
      await call();
      done();
    } catch (e) {
      setFailed((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return { busy, run, failed: failed === null ? null : <Failed why={failed} /> };
}

function Failed({ why }: { why: string }) {
  return (
    <p role="alert" className="rounded-md border border-destructive/30 bg-destructive/10 p-3">
      That did not work: {why}
    </p>
  );
}

/** A button that asks once, and says what ends and what stays. */
export function AskFirst({
  button,
  label,
  title,
  points,
  yes,
  doing,
  no,
  call,
  done,
}: {
  button: string;
  /** The button for somebody who does not see beside what it stands. */
  label: string;
  title: string;
  points: React.ReactNode[];
  yes: string;
  doing: string;
  no: string;
  call: () => Promise<unknown>;
  done: () => void;
}) {
  const [asked, setAsked] = React.useState(false);
  const heading = React.useRef<HTMLHeadingElement>(null);
  const opener = React.useRef<HTMLButtonElement>(null);
  const was = React.useRef(false);
  const id = React.useId();
  // The focus goes with the question, and back to the button.
  React.useEffect(() => {
    if (asked) heading.current?.focus();
    else if (was.current) opener.current?.focus();
    was.current = asked;
  }, [asked]);
  const { busy, run, failed } = useCall(call, () => {
    setAsked(false);
    done();
  });

  if (!asked) {
    return (
      <Button ref={opener} size="sm" variant="outline" aria-label={label} onClick={() => setAsked(true)}>
        {button}
      </Button>
    );
  }
  return (
    <section aria-labelledby={id} className="w-full space-y-3 rounded-md border border-border bg-muted/40 p-4">
      <h3 id={id} ref={heading} tabIndex={-1} className="font-semibold focus:outline-hidden">
        {title}
      </h3>
      <ul className="list-disc space-y-1 pl-5">
        {points.map((point, i) => (
          <li key={i}>{point}</li>
        ))}
      </ul>
      <div className="flex flex-wrap gap-2">
        <Button size="sm" variant="destructive" onClick={run} disabled={busy}>
          {busy ? doing : yes}
        </Button>
        <Button size="sm" variant="outline" onClick={() => setAsked(false)} disabled={busy}>
          {no}
        </Button>
      </div>
      {failed}
    </section>
  );
}
