"use client";

import * as React from "react";

import { Button } from "@/design";

/** Lines for a terminal, with a button that copies all of them. `about`: what they are for, for whoever does not see them. */
export function CopyBlock({ text, about }: { text: string; about: string }) {
  const block = React.useRef<HTMLPreElement>(null);
  const [copied, setCopied] = React.useState<"yes" | "no">();
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied("yes");
    } catch {
      if (block.current) window.getSelection()?.selectAllChildren(block.current);
      setCopied("no");
    }
  };
  return (
    <div>
      <pre ref={block} className="codeb whitespace-pre-wrap">
        {text}
      </pre>
      <div className="row" style={{ marginTop: 12 }}>
        <Button small look="line" about={about} onClick={() => void copy()}>
          Copy
        </Button>
        <p role="status" className="small soft">
          {copied === "yes" ? "Copied." : copied === "no" ? "Your browser did not copy it. It is marked now: copy it yourself." : ""}
        </p>
      </div>
    </div>
  );
}
