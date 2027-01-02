import * as React from "react";
import type { Route } from "next";
import Link from "next/link";
import { signOut } from "next-auth/react";

import { Button, ButtonLink, Device, Head } from "@/design";
import { ApiError } from "@/lib/api";
import { door, MY } from "@/lib/door";
import type { MachineWatch } from "@/lib/use-machine-watch";

/** What the page for a Mac and the one for other computers have in common. */

/** The sign-in page, which leads back here. */
export const SIGN_IN = door("/connect") as Route;
/** A browser that has not left the page by then does not leave it any more. */
export const LEAVES_MS = 10_000;

/** Who is signed in. `email` may be "". */
export interface Account {
  id: string;
  email: string;
}

export const isIn = (email: string) => `It is in your account${email ? ` ${email}` : ""}.`;
export const theAccount = ({ email }: Account) => (email ? `the account ${email}` : "your account");

export const OneMoment = () => <Head tone="sun" title="One moment" />;

export const AnotherAccount = ({ back = SIGN_IN }: { back?: Route }) => (
  <p className="mt-1">
    <Button look="word" onClick={() => signOut({ callbackUrl: back })}>
      Use another account
    </Button>
  </p>
);

export function SignInFirst({ name, os, machine }: { name: string; os: "mac" | "linux" | "win"; machine: string | null }) {
  return (
    <Head tone="sun" picture={<Device os={os} />} title={machine ? `Sign in to change ${name}` : `Sign in to connect ${name}`} lead="Then you come back to this page.">
      <div className="row acts1">
        <ButtonLink href={SIGN_IN}>Sign in</ButtonLink>
      </div>
      <p className="small soft mt-5">
        ioGrid is open to people whom we have invited. <Link href="/ask?for=mac">Ask for an invitation</Link>
      </p>
    </Head>
  );
}

/** `it`: "the Mac", "this computer". */
export function Status({ watch: { machine, end, failing }, it }: { watch: MachineWatch; it: string }) {
  if (end === "online") return <b className="break-words">{machine?.name ?? "It"} has given its first sign.</b>;
  if (end === "signed-out") {
    return (
      <p>
        You were signed out, so this page cannot look for {it}. <Link href={door(MY.macs) as Route}>Sign in again</Link>
      </p>
    );
  }
  if (end === "expired") return <p>There was no sign of the program on {it} yet. Look whether it is awake and has internet.</p>;
  return <p>{failing ? "ioGrid does not answer right now. This page goes on asking." : `The program on ${it} starts again. We wait for its first sign, in a moment.`}</p>;
}

export const isAnother = (err: unknown) => err instanceof ApiError && err.code === "another_account";

export function errorText(err: unknown, back: Route = SIGN_IN): React.ReactNode {
  const status = err instanceof ApiError ? err.status : 0;
  if (status === 401) {
    return (
      <>
        You were signed out. <Link href={back}>Sign in again</Link>
      </>
    );
  }
  if (status === 429) return "You have tried too often. Try again in a few minutes.";
  return "ioGrid does not answer. Try again in a moment.";
}
