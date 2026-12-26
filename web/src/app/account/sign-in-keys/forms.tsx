"use client";

import { signOut } from "next-auth/react";
import { type ComponentProps, type FormEvent, type ReactNode, useId, useState } from "react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { LARGEST_FILE, NOT_THE_FILE } from "@/lib/apple-file";
import { formatWhen } from "@/lib/format";

/** When it was stored; without a time an operator has done it. */
export interface StoredAt {
  at?: string;
  keyId?: string;
}

/** How a step has ended. */
export interface Answer {
  problem?: string;
  /** Only a new sign-in helps. */
  signIn?: boolean;
  /** `closed`: it was the second one, and the page is gone. */
  stored?: StoredAt & { closed: boolean };
}
type Store = (form: FormData) => Promise<Answer>;

const HERE = "/account/sign-in-keys";

export function SignInAgain() {
  return (
    <Button type="button" onClick={() => signOut({ callbackUrl: `/account?callbackUrl=${encodeURIComponent(HERE)}` })}>
      Sign in again
    </Button>
  );
}

interface Kept {
  store: Store;
  stored?: StoredAt;
}

export function KeyForms({ google, apple }: { google: Kept; apple: Kept }) {
  // With the second one the page is gone: then nothing on it can be typed in again.
  const [closed, setClosed] = useState(false);
  const both = { closed, onClosed: () => setClosed(true) };
  return (
    <div className="max-w-md space-y-10">
      <GoogleForm {...google} {...both} />
      <AppleForm {...apple} {...both} />
    </div>
  );
}

type PartProps = Kept & { closed: boolean; onClosed: () => void };

function GoogleForm(props: PartProps) {
  return (
    <Part title="Google" {...props}>
      <Field label="Client ID" name="client-id" />
      <Field label="Client secret" name="client-secret" />
    </Part>
  );
}

function AppleForm(props: PartProps) {
  return (
    <Part title="Apple" {...props}>
      {/* No `accept`: an iPhone does not know what a .p8 is, and would not let him choose it. */}
      <Field
        label="The file from Apple"
        hint="Its name begins with AuthKey_ and ends in .p8."
        name="file"
        type="file"
        className="h-auto py-2.5"
        onChange={({ target }) => {
          const id = /^AuthKey_([A-Z0-9]{10})/.exec(target.files?.[0]?.name ?? "")?.[1];
          const field = target.form?.elements.namedItem("key-id") as HTMLInputElement | null;
          if (id && field && !field.value) field.value = id;
        }}
      />
      <Field label="Services ID" name="services-id" />
      <Field label="Key ID" hint="Ten characters, from the name of the file." name="key-id" autoCapitalize="characters" />
      <Field label="Team ID" hint="Ten characters, under Membership details." name="team-id" autoCapitalize="characters" />
    </Part>
  );
}

function Part({ title, store, stored, closed, onClosed, children }: PartProps & { title: string; children: ReactNode }) {
  const [answer, setAnswer] = useState<Answer>();
  const [busy, setBusy] = useState(false);
  const done = answer?.stored ?? stored;

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy) return;
    const form = event.currentTarget;
    const file = new FormData(form).get("file");
    if (file instanceof File && file.size > LARGEST_FILE) return setAnswer({ problem: NOT_THE_FILE });
    setBusy(true);
    const now = await store(new FormData(form)).catch(
      (): Answer => ({ problem: "We do not know whether that was stored: no answer came. Load this page again to see it." }),
    );
    if (now.stored) form.reset();
    if (now.stored?.closed) onClosed();
    setAnswer(now);
    setBusy(false);
  }

  // `action` is for the moment before this page is awake: without it a browser would put what is
  // typed in into the address.
  const form = (
    <form action={store as never} onSubmit={submit} className="space-y-4">
      {children}
      <Button type="submit" className="w-full" disabled={busy}>
        {busy ? "Storing…" : "Store"}
      </Button>
      {answer?.problem ? (
        <div role="alert" className="space-y-3 rounded-md border border-destructive/50 bg-destructive/10 p-3 text-sm">
          <p>{answer.problem}</p>
          {answer.signIn ? <SignInAgain /> : null}
        </div>
      ) : null}
    </form>
  );
  return (
    <section aria-label={title} className="space-y-4">
      <h2 className="text-lg font-semibold">{title}</h2>
      {done ? (
        <div role="status" className="rounded-md border border-border bg-muted p-3 text-sm">
          <p suppressHydrationWarning>
            Stored{done.at ? `, ${formatWhen(done.at)}` : ""}.{done.keyId ? ` Key ID ${done.keyId}.` : ""}
          </p>
          <p className="mt-1 text-muted-foreground">
            {answer?.stored?.closed
              ? "Both are stored, and this page is closed now. Sign out and try both buttons."
              : "Its button is on the sign-in page within a minute."}
          </p>
        </div>
      ) : null}
      {!done ? (
        form
      ) : done.at && !closed ? (
        <details>
          <summary className="cursor-pointer text-sm underline">Something was wrong with it: type it in again</summary>
          <div className="pt-4">{form}</div>
        </details>
      ) : null}
    </section>
  );
}

function Field({ label, hint, className, ...input }: { label: string; hint?: string } & ComponentProps<typeof Input>) {
  const id = useId();
  return (
    <div className="space-y-1.5">
      <label htmlFor={id} className="block text-sm font-medium">
        {label}
      </label>
      {/* 16 px, or an iPhone zooms in and the page no longer fits. */}
      <Input
        id={id}
        required
        autoComplete="off"
        autoCorrect="off"
        autoCapitalize="none"
        spellCheck={false}
        aria-describedby={hint && `${id}-hint`}
        className={`text-base ${className ?? ""}`}
        {...input}
      />
      {hint ? (
        <p id={`${id}-hint`} className="text-xs text-muted-foreground">
          {hint}
        </p>
      ) : null}
    </div>
  );
}
