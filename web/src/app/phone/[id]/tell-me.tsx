"use client";

import * as React from "react";

import { Button } from "@/design";
import { tellMe } from "@/lib/phones";
import { useFresh } from "@/lib/use-while-seen";

/** Instead of looking again and again. Only where ioGrid sends such mails at all. */
export function TellMe({ workspace, id, tells }: { workspace: string; id: string; tells?: boolean }) {
  const { value } = useFresh<{ mails?: boolean }>("/api/v1/account/notifications");
  const [at, setAt] = React.useState<"asked" | "busy" | "no">();
  if (!value?.mails && !tells) return null;
  const ask = async () => {
    setAt("busy");
    try {
      await tellMe(workspace, id);
      setAt("asked");
    } catch {
      setAt("no");
    }
  };
  // Another one of the same workspace may have asked: then it is no mail to him.
  const known = at === "asked" ? "We write you one mail when it opens." : tells && "Whoever asked for it gets one mail when it opens.";
  return (
    <div className="mt-6">
      {known ? null : (
        <Button disabled={at === "busy"} onClick={() => void ask()}>
          Write me a mail when it opens
        </Button>
      )}
      <p role="status" className={known || at === "no" ? "mt-3.5" : "vh"}>
        {known || (at === "no" && "That did not work. Try it again.")}
      </p>
    </div>
  );
}
