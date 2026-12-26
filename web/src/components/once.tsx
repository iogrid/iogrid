"use client";

import * as React from "react";

import { Button, LinkBox } from "@/design";

interface OnceProps {
  /** The secret itself. It is only in the memory of the page: not in its address, and in nothing that the browser keeps. */
  text: string;
  /** How it is read. */
  shows?: string;
  /** What it is called. */
  label: string;
  /** Said when it is copied. */
  then: string;
  /** It is a link that goes on to somebody: under this name, with the sheet of the device, where there is one. */
  sends?: string;
}

/** Something that is shown this one time: to copy it, and to mark it where the browser does not copy. */
export function Once({ text, shows = text, label, then, sends }: OnceProps) {
  const field = React.useRef<HTMLInputElement>(null);
  const [copied, setCopied] = React.useState<"yes" | "no">();
  React.useEffect(() => {
    if (copied === "no") field.current?.select();
  }, [copied]);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied("yes");
    } catch {
      setCopied("no");
    }
  };
  const send = () =>
    navigator.share({ title: sends, url: text }).catch((e: unknown) => {
      // He has closed the sheet of his device: that is no mistake.
      if (!(e instanceof DOMException && e.name === "AbortError")) void copy();
    });
  return (
    <>
      <LinkBox address={shows}>
        <Button small onClick={() => void copy()}>
          {copied === "yes" ? "Copied" : "Copy"}
        </Button>
      </LinkBox>
      <p role="status" className={copied ? "small" : "vh"} style={{ marginTop: copied ? 10 : 0 }}>
        {copied === "yes" ? then : copied === "no" ? "Your browser did not copy it. Mark this line and copy it yourself:" : ""}
      </p>
      {copied === "no" ? <input ref={field} className="inp" readOnly value={text} aria-label={label} onFocus={(e) => e.target.select()} style={{ marginTop: 8 }} /> : null}
      {sends && typeof navigator.share === "function" ? (
        <p style={{ marginTop: 18 }}>
          <Button wide onClick={() => void send()}>
            Send
          </Button>
        </p>
      ) : null}
    </>
  );
}
