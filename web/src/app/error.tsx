"use client";

import * as React from "react";

import { Button, Head } from "@/design";

/** When a page breaks. That is our fault, and it says that nothing is lost. */
export default function Failed({ error, reset }: { error: Error; reset: () => void }) {
  React.useEffect(() => console.error(error), [error]);
  return (
    <main id="page" className="io">
      <Head title="We cannot reach ioGrid." lead="That is our fault. Nothing of yours is lost.">
        <div className="row" style={{ marginTop: 24 }}>
          <Button onClick={reset}>Try again</Button>
        </div>
      </Head>
    </main>
  );
}
