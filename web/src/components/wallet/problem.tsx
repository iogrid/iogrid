"use client";

import { signOut } from "next-auth/react";
import { Button } from "@/components/ui/button";

export interface Problem {
  text: string;
  /** His sign-in is too old for this. */
  signIn?: boolean;
}

/** What went wrong with a wallet. It stays until he does something. `here` is where a new sign-in leads back to. */
export function WalletProblem({ problem, here }: { problem: Problem | null; here: string }) {
  if (!problem) return null;
  return (
    <div role="alert" className="mt-3 rounded-md border border-border-strong p-3">
      <p>{problem.text}</p>
      {problem.signIn ? (
        <Button
          type="button"
          className="mt-2"
          onClick={() => signOut({ callbackUrl: `/account?callbackUrl=${encodeURIComponent(here)}` })}
        >
          Sign in again
        </Button>
      ) : null}
    </div>
  );
}
