"use client";

import * as React from "react";
import { Check, Copy } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { useAfter } from "@/lib/use-after";

/** A command to run on a machine, with a button that copies it. */
export function CommandBox({ text }: { text: string }) {
  const [copied, setCopied] = React.useState(false);
  const after = useAfter();
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
      after(2_000, () => setCopied(false));
    } catch {
      toast.error("Copying failed. Select the command and copy it yourself.");
    }
  };
  return (
    <div className="rounded-md border border-border bg-muted p-3">
      <pre className="whitespace-pre-wrap break-all font-mono text-sm text-foreground">
        <code data-testid="install-command">{text}</code>
      </pre>
      <Button size="sm" className="mt-3" onClick={copy}>
        {copied ? (
          <Check className="h-4 w-4" aria-hidden />
        ) : (
          <Copy className="h-4 w-4" aria-hidden />
        )}
        <span aria-live="polite">{copied ? "Copied" : "Copy the command"}</span>
      </Button>
    </div>
  );
}
