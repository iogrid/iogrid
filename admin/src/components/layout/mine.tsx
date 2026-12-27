"use client";

import * as React from "react";

import { Button } from "@/design/button";
import { initial } from "@/design/small";

/** The initial of who is signed in; behind it the address and the way out. It opens without JavaScript too. */
export function Mine({ address, leave }: { address: string; leave: () => Promise<void> }) {
  const ref = React.useRef<HTMLDetailsElement>(null);
  const close = () => ref.current?.removeAttribute("open");
  return (
    <details
      ref={ref}
      className="who"
      onKeyDown={(e) => {
        if (e.key !== "Escape" || !ref.current?.open) return;
        close();
        ref.current.querySelector("summary")?.focus();
      }}
      onBlur={(e) => {
        if (e.relatedTarget && !e.currentTarget.contains(e.relatedTarget)) close();
      }}
    >
      <summary className="ava" aria-label={`You, ${address}`}>
        {initial(address)}
      </summary>
      <div>
        <p className="small soft" style={{ marginBottom: 12 }}>
          {address}
        </p>
        <form action={leave as never}>
          <Button type="submit" look="line" small>
            Sign out
          </Button>
        </form>
      </div>
    </details>
  );
}
