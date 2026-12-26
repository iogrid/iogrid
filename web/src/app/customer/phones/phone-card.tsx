"use client";

import * as React from "react";
import Link from "next/link";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { phoneWindow } from "@/lib/demo/own-window";
import { formatGrid } from "@/lib/grid";
import {
  billingOf,
  deletePhone,
  enough,
  FOR_GOOD,
  goToPhone,
  inMinutes,
  isPause,
  pausesHere,
  lasts,
  NO_TOKENS,
  pausePhone,
  renamePhone,
  isLost,
  saved,
  stopped,
  why,
  type Phone,
  type PhoneCredit,
} from "@/lib/phones";

const KIND = { android: "Android", ios: "iPhone" } as const;

/** What the phone does now, in one line. */
function doesNow(phone: Phone, hasTokens: boolean): string {
  const { opening, last, state } = phone;
  if (state === "saving" && !isLost(phone)) return "Paused, and being saved";
  if (state !== "running") {
    const words = last && stopped(last.reason);
    // Why it ended is of no use to him once he has bought more: it reads as if they were gone already.
    const over = words === NO_TOKENS && hasTokens;
    return words && !isPause(words) && !over ? `Paused. ${words.title}` : "Paused";
  }
  if (opening?.state === "waiting") return "Waiting for a free machine";
  if (opening?.state !== "running") return "Starting";
  const since = opening.picture_at ? Math.floor((Date.now() - Date.parse(opening.picture_at)) / 60_000) : 0;
  return since > 0 ? `Running for ${inMinutes(since)}` : "Running";
}

interface Props {
  workspace: string;
  phone: Phone;
  credit?: PhoneCredit;
  /** Another phone is open, and uses the same tokens. */
  others: boolean;
  /** He has just made it, and the next step is to open it. */
  isNew: boolean;
  onChanged(): void;
  /** It was temporary, and he has closed it. */
  onGone(): void;
}

export function PhoneCard({ workspace, phone, credit, others, isNew, onChanged, onGone }: Props) {
  const { id, name, platform } = phone;
  const [renames, setRenames] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [failed, setFailed] = React.useState<string>();
  const deletes = React.useRef<HTMLDialogElement>(null);
  const pauses = React.useRef<HTMLDialogElement>(null);
  const open = React.useRef<HTMLButtonElement>(null);
  const title = React.useId();
  React.useEffect(() => {
    if (isNew) open.current?.focus();
  }, [isNew]);

  const runs = phone.state === "running";
  const tokens = lasts(credit, platform);
  const buys = !runs && (tokens?.none || credit?.frozen);
  /** There are some, but they are held for something else. */
  const more = !credit?.frozen && tokens !== undefined && tokens.minutes > 0n;

  const step = async (what: () => Promise<unknown>): Promise<boolean> => {
    setBusy(true);
    setFailed(undefined);
    try {
      await what();
      return true;
    } catch (e) {
      setFailed(why(e));
      return false;
    } finally {
      setBusy(false);
      onChanged();
    }
  };

  /** With a temporary phone that is the end of it. */
  const close = async (what: typeof pausePhone) => {
    if (what === pausePhone) pausesHere(id);
    if ((await step(() => what(workspace, id))) && !phone.stays) onGone();
  };

  return (
    <article aria-labelledby={title} className="rounded-lg border border-border bg-card p-4 sm:p-5">
      <div className="flex items-start gap-4">
        <span aria-hidden="true" className="flex h-12 w-12 shrink-0 items-center justify-center rounded-xl bg-primary text-xl font-bold text-primary-foreground">
          {[...name][0]?.toUpperCase()}
        </span>
        <div className="min-w-0 flex-1">
          {renames ? (
            <Rename
              name={name}
              busy={busy}
              onClose={() => setRenames(false)}
              onName={async (to) => {
                if (await step(() => renamePhone(workspace, id, to))) setRenames(false);
              }}
            />
          ) : (
            <h2 id={title} className="truncate text-lg font-semibold">
              {name}
            </h2>
          )}
          <p className="text-sm text-muted-foreground">
            {KIND[platform] ?? "Phone"}
            {phone.app !== name && ` with ${phone.app}`}
            {!phone.stays && ", temporary"}
          </p>
          <p role="status" className="mt-1 text-sm font-medium">
            {doesNow(phone, tokens !== undefined && tokens.minutes > 0n)}
          </p>
          <p className="mt-1 text-sm text-muted-foreground">{saved(phone)}</p>
        </div>
      </div>

      <div className="mt-4 flex flex-wrap gap-2">
        <div className="flex gap-2">
          {buys ? (
            <Button asChild size="lg" variant={more ? "secondary" : "default"} aria-describedby={`${title}-cost`}>
              <Link href={billingOf(workspace)}>{more ? "Buy more tokens" : "Buy tokens to open it"}</Link>
            </Button>
          ) : (
            <Button ref={open} size="lg" className="min-w-28" aria-describedby={`${title}-cost`} onClick={() => goToPhone(workspace, id, runs, (own) => phoneWindow("", own))}>
              Open
            </Button>
          )}
          {runs && (
            <Button size="lg" variant="secondary" disabled={busy} onClick={() => (phone.stays ? void close(pausePhone) : pauses.current!.showModal())}>
              Pause
            </Button>
          )}
        </div>
        <div className="flex gap-2">
          <Button size="lg" variant="ghost" className="px-4" disabled={renames} onClick={() => setRenames(true)}>
            Rename
          </Button>
          <Button size="lg" variant="ghost" className="px-4" onClick={() => deletes.current!.showModal()}>
            Delete
          </Button>
        </div>
      </div>

      <p id={`${title}-cost`} className="mt-3 text-sm text-muted-foreground">
        <Cost tokens={tokens} credit={credit} platform={platform} workspace={workspace} runs={runs} others={others} />
      </p>
      {failed && (
        <p role="alert" className="mt-3 rounded-md border border-warning p-3 text-sm">
          {failed}
        </p>
      )}

      <Question ref={deletes} title={`Delete “${name}”?`} yes="Delete it" no="Keep it" onYes={() => void close(deletePhone)}>
        {runs && "It is open, and is closed by that. "}
        {phone.stays ? `You can bring it back for 7 days. After that it is gone, with its app${phone.data ? " and all that is saved in it" : ""}.` : "It is temporary, so you cannot bring it back."}
      </Question>
      {!phone.stays && (
        <Question ref={pauses} title={`Pause “${name}”?`} yes="Pause it" no="Keep it open" onYes={() => void close(pausePhone)}>
          {FOR_GOOD}
        </Question>
      )}
    </article>
  );
}

const Question = React.forwardRef<HTMLDialogElement, { title: string; yes: string; no: string; onYes(): void; children: React.ReactNode }>(
  function Question({ title, yes, no, onYes, children }, ref) {
    const id = React.useId();
    const shut = (e: React.MouseEvent) => e.currentTarget.closest("dialog")!.close();
    return (
      <dialog ref={ref} aria-labelledby={id} className="m-auto max-w-sm rounded-lg border border-border bg-background p-6 text-foreground backdrop:bg-neutral-900/60">
        <h3 id={id} className="text-lg font-semibold">
          {title}
        </h3>
        <p className="mt-2 text-muted-foreground">{children}</p>
        <div className="mt-6 flex gap-2">
          <Button
            onClick={(e) => {
              shut(e);
              onYes();
            }}
          >
            {yes}
          </Button>
          <Button variant="secondary" onClick={shut}>
            {no}
          </Button>
        </div>
      </dialog>
    );
  },
);

interface CostProps extends Pick<Props, "workspace" | "credit" | "others"> {
  tokens: ReturnType<typeof lasts>;
  platform: Phone["platform"];
  runs: boolean;
}

/** What it costs, what there is, and where to get more before it is too late. */
function Cost({ tokens, credit, platform, workspace, runs, others }: CostProps) {
  if (!tokens || !credit) return <>It uses tokens by the minute, {COUNTS}.{runs && GOES_ON}</>;
  const price = `${formatGrid(tokens.price)} for each started minute`;
  if (credit.frozen) return <>{price}. Your tokens cannot be used right now. Write to us, and we tell you why.</>;
  const held = !runs && tokens.none && tokens.minutes > 0n;
  // How long the tokens last stands once for all open phones: on the card of the only one, or above the list.
  const elsewhere = others && (runs || !tokens.none);
  const have = held
    ? `You have ${formatGrid(credit.balance)}, and they are reserved for what runs now or has just ended. What is not used comes back when that is counted. Then you can open it.`
    : enough(credit, platform);
  return (
    <>
      {price}, {COUNTS}.{!elsewhere && ` ${have}`}
      {runs && GOES_ON}
      {tokens.little && !elsewhere && (runs || !tokens.none) && (
        <>
          {" "}
          <Link href={billingOf(workspace)} className="font-medium text-foreground underline underline-offset-4">
            Buy tokens
          </Link>
        </>
      )}
    </>
  );
}
const COUNTS = "counted from the moment your phone is there";
const GOES_ON = " It goes on until you pause it, also when you close its window.";

function Rename({ name, busy, onName, onClose }: { name: string; busy: boolean; onName(to: string): void; onClose(): void }) {
  const field = React.useRef<HTMLInputElement>(null);
  React.useEffect(() => field.current!.select(), []);
  return (
    <form
      className="mb-2 flex flex-wrap gap-2"
      onSubmit={(e) => {
        e.preventDefault();
        const to = field.current!.value.trim();
        if (!to || to === name) onClose();
        else onName(to);
      }}
      onKeyDown={(e) => e.key === "Escape" && onClose()}
    >
      <Input ref={field} aria-label="Name of the phone" defaultValue={name} maxLength={60} className="h-11 min-w-0 flex-1 basis-40 text-base" />
      <Button type="submit" size="lg" disabled={busy}>
        Save
      </Button>
      <Button size="lg" variant="secondary" type="button" onClick={onClose}>
        Cancel
      </Button>
    </form>
  );
}
