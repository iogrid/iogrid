"use client";

import * as React from "react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { forItsBrowser, notALink } from "@/lib/demo/link";
import type { Linked, ToServer } from "@/lib/demo/protocol";

import { Sheet } from "./sheet";

/** The app may have to start before it gets the link. An older phone never answers: it does not know the question. */
const ANSWERS_WITHIN = 15_000;
/** The good answer goes by itself: he looks at the app. */
const READ_WITHIN = 8_000;

const BECAUSE = {
  not_of_this_app: "The app does not open this link. Only a link with a beginning that the app itself has declared reaches it.",
  failed: "The phone could not open the link. Is the app running? Then please try it again.",
  nothing: "Nothing came back about the link. This phone may not be able to open links yet.",
};
/** On a phone with several apps. At its lock Android opens nothing. */
const ONE_OF_THEM = (android: boolean) => ({
  not_of_this_app: "No app on this phone opens this link. Only a link with a beginning that one of them has declared reaches it.",
  failed: `The phone could not open the link. ${android ? "If it is locked, unlock it first. Then please" : "Please"} try it again.`,
});

interface Props {
  /** The phone has several apps. The link goes to the one that has declared it. */
  whole: boolean;
  /** It opens web pages, too. */
  pages: boolean;
  android: boolean;
  locked: boolean;
  /** The last answer of the phone. */
  linked?: Linked;
  tell(m: ToServer): void;
  /** Gives the keys to the app. */
  toApp(): void;
}

/**
 * Opens a link in the app: a sheet with a field, and what became of it as a line over the picture. The link can hold a secret. So
 * it is only in the field and in the one message, and never in the address of the page or in what the page keeps.
 */
export const AppLink = React.forwardRef<HTMLDialogElement, Props>(function AppLink({ whole, pages, android, locked, linked, tell, toApp }, ref) {
  const own = React.useRef<HTMLDialogElement>(null);
  React.useImperativeHandle(ref, () => own.current!, []);
  const field = React.useRef<HTMLInputElement | null>(null);
  const [wrong, setWrong] = React.useState("");
  /** The number of his last link, until he does not need its answer any more. */
  const [asked, setAsked] = React.useState<number>();
  const [late, setLate] = React.useState(false);
  const last = React.useRef(0);
  const is = asked !== undefined && linked?.id === asked ? linked.is : undefined;

  React.useEffect(() => {
    if (asked === undefined) return;
    if (is === "opened") field.current!.value = "";
    const t = is === "opened" ? setTimeout(() => setAsked(undefined), READ_WITHIN) : is ? undefined : setTimeout(() => setLate(true), ANSWERS_WITHIN);
    return () => clearTimeout(t);
  }, [asked, is]);

  const open = (e: React.FormEvent) => {
    e.preventDefault();
    const typed = field.current!.value.trim();
    const link = pages ? forItsBrowser(typed) : typed;
    const why = notALink(link, pages);
    setWrong(why ?? "");
    if (why) return field.current!.focus();
    // The sheet goes at once: the app is under it, and iOS may ask something there.
    own.current!.close();
    setLate(false);
    setAsked(++last.current);
    tell({ t: "link", id: last.current, link });
    toApp();
  };

  const why = is && is !== "opened" ? (whole ? ONE_OF_THEM(android) : BECAUSE)[is] : !is && late ? BECAUSE.nothing : undefined;
  const says = asked === undefined ? "" : (why ?? (is ? `The link is open.${android ? "" : " If the phone asks first, tap Open there."}` : "The phone opens the link."));
  const id = React.useId();
  return (
    <>
      <Sheet ref={own} title={whole ? "Open a link" : "Open a link in the app"} close="Close without a link">
        <form className="px-3 pb-[max(1.25rem,env(safe-area-inset-bottom))]" onSubmit={open} noValidate>
          <label htmlFor={id} className="text-sm text-muted-foreground">
            {pages
              ? "The address of a web page, or a link of one of your apps."
              : `A link of ${whole ? "one of your apps" : "the app itself"}, for example to sign in, to pay or to connect.`}{" "}
            It is sent to the phone and not kept.
          </label>
          <Input
            id={id}
            // The attribute itself, for the sheet that opens. React's own takes the focus at once, while it is closed.
            ref={(el) => {
              field.current = el;
              el?.setAttribute("autofocus", "");
            }}
            className="mt-3 h-11 text-base"
            placeholder={pages ? "example.org" : "example://connect"}
            autoComplete="off"
            autoCapitalize="none"
            autoCorrect="off"
            spellCheck={false}
            inputMode="url"
            enterKeyHint="go"
            aria-invalid={wrong !== ""}
            aria-describedby={`${id}-wrong`}
            onInput={() => setWrong("")}
          />
          <p id={`${id}-wrong`} role="status" className="mt-1.5 min-h-5 text-sm text-destructive">
            {wrong}
          </p>
          <Button type="submit" size="lg" className="mt-2 w-full" disabled={locked}>
            Open the link
          </Button>
        </form>
      </Sheet>
      <div className={says ? "mt-3 rounded-lg border border-border bg-background px-4 py-3 text-sm" : "sr-only"}>
        {/* It is there before it says something: only then a screen reader reads that out. */}
        <p aria-live="polite">{says}</p>
        {why && (
          <div className="mt-3 flex flex-wrap gap-2">
            <Button size="lg" onClick={() => own.current!.showModal()}>
              Change the link
            </Button>
            <Button
              variant="secondary"
              size="lg"
              onClick={() => {
                setAsked(undefined);
                toApp();
              }}
            >
              Close
            </Button>
          </div>
        )}
      </div>
    </>
  );
});
