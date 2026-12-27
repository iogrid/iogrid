"use client";

import { signOut } from "next-auth/react";
import { Button } from "@/design";
import { door } from "@/lib/door";

export interface Problem {
  text: string;
  /** His sign-in is too old for this. */
  signIn?: boolean;
}

/** What went wrong with a wallet. It stays until he does something. `here` is where a new sign-in leads back to. */
export function WalletProblem({ problem, here }: { problem: Problem | null; here: string }) {
  if (!problem) return null;
  return (
    <div role="alert" className="needs bad" style={{ marginTop: 14 }}>
      <p>{problem.text}</p>
      {problem.signIn ? (
        <Button small onClick={() => signOut({ callbackUrl: door(here) })}>
          Sign in again
        </Button>
      ) : null}
    </div>
  );
}
