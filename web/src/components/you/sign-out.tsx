"use client";

import * as React from "react";
import { signOut } from "next-auth/react";

import { Button } from "@/design";

export function SignOut() {
  const [busy, setBusy] = React.useState(false);
  return (
    <Button
      look="line"
      small
      busy={busy}
      style={{ marginTop: 14 }}
      onClick={() => {
        setBusy(true);
        signOut({ callbackUrl: "/" }).catch(() => setBusy(false));
      }}
    >
      Sign out
    </Button>
  );
}
