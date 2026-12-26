"use client";

import * as React from "react";

import { FocusedHeading } from "@/components/visitor-message";
import { Logo, Phone as Drawn, Still } from "@/design";
import { isOwnWindow } from "@/lib/demo/own-window";
import { aboutOf, homeOf, phonesOf, type Phone } from "@/lib/phones";
import { useTitle } from "@/lib/use-title";
import { cn } from "@/lib/utils";

/**
 * What stands around everything on the page of a phone. This page has a stricter policy than the others
 * (src/middleware.ts): the next one must be loaded anew, so the links here are plain ones, and what our server
 * draws has no `style` of its own.
 */

interface Own {
  workspace: string;
  id: string;
  phone?: Phone;
  /** He has just bought so many GRID for it: "25". */
  paid?: string;
  /** What the page shows has stood there for a moment (lib/use-settled.ts): its buttons take a press. */
  ready: boolean;
}
export const Mine = React.createContext<Own>({ workspace: "", id: "", ready: true });
export const useMine = () => React.useContext(Mine);

/** This page has a window for itself. Our server does not know that. */
export function useOwnWindow(): boolean {
  const [own, setOwn] = React.useState(false);
  React.useEffect(() => setOwn(isOwnWindow()), []);
  return own;
}

/** Leads home. In a window of its own there is no way to another page: the page with all phones lies behind it. */
export function Way({ className = "logo", children }: { className?: string; children?: React.ReactNode }) {
  const { workspace } = useMine();
  const inside = children ?? (
    <>
      <Logo />
      <span className="vh">io </span>Grid
    </>
  );
  if (useOwnWindow())
    return (
      <span className={className} aria-hidden="true">
        {inside}
      </span>
    );
  return (
    // eslint-disable-next-line @next/next/no-html-link-for-pages
    <a className={className} href={homeOf(workspace)}>
      {inside}
      <span className="vh"> home</span>
    </a>
  );
}

/** The way back to all of them. */
export function AllPhones({ full }: { full?: boolean }) {
  const { workspace } = useMine();
  const look = full ? "btn" : "txt";
  return useOwnWindow() ? (
    <button type="button" className={look} onClick={() => window.close()}>
      Close this window
    </button>
  ) : (
    <a className={look} href={phonesOf(workspace)}>
      My phones
    </a>
  );
}

/** The page about this phone, beside it: what he does there does not close the phone. */
export const aboutIt = ({ workspace, id }: Pick<Own, "workspace" | "id">, bring = false) => `${aboutOf(workspace, id)}${bring ? "&bring=1" : ""}`;

/** The whole screen, and nothing else on the page can be moved. `app`: the phone is there. */
export const Whole = ({ of, children }: { of: "app" | "wait"; children: React.ReactNode }) => (
  <div data-full={of} className={cn("own1 fixed inset-x-0 top-0 z-50 h-dvh [-webkit-tap-highlight-color:transparent]", of === "app" ? "overflow-clip [-webkit-touch-callout:none]" : "overflow-y-auto overscroll-contain")}>
    {children}
  </div>
);

interface ToldProps {
  title: string;
  /** What the tab says, where that is something else. `null`: somebody else on this page says it (lib/use-title.ts). */
  tab?: string | null;
  text: React.ReactNode;
  /** What changes while he reads it. */
  now?: React.ReactNode;
  /** The buttons. */
  children?: React.ReactNode;
  /** Below them. */
  after?: React.ReactNode;
}

/** The phone does not run: what happened, what is safe, one button. */
export function Told({ title, tab = title, text, now, children, after }: ToldProps) {
  useTitle(tab ?? undefined); // he may be in another one
  const { phone, ready } = useMine();
  return (
    <section className="head field night msgp">
      <header className="top">
        <Way />
      </header>
      <div className="in1 two mid">
        <div>
          <FocusedHeading key={title}>{title}</FocusedHeading>
          <p className="lead mt-3.5">{text}</p>
          <p role="status" className={now ? "lead mt-3.5" : "vh"}>
            {now}
          </p>
          <Still ready={ready} className="row mt-6">
            {children}
          </Still>
          {after}
        </div>
        <div className="mpic">
          <div className="cp1">
            <Drawn kind={phone?.platform} state="paused" apps={phone ? (phone.apps?.length ? phone.apps.map((a) => a.app) : [phone.app]) : []} />
          </div>
        </div>
      </div>
    </section>
  );
}
