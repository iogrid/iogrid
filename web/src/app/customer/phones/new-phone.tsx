"use client";

import * as React from "react";

import { Input } from "@/components/ui/input";
import { formatGrid } from "@/lib/grid";
import { lasts, makePhone, newPrice, TAKES, type Phone, type PhoneCredit, type Phones } from "@/lib/phones";
import type { Platform } from "@/lib/platform";

import { AppForm, choice } from "./app-form";

interface Props {
  workspace: string;
  /** For which phones there is a machine for this workspace. */
  platforms: Platform[];
  /** What he does in a phone that stays is saved. */
  keeps: boolean;
  /** These have a home screen, and as many apps as he puts on them. */
  whole: Platform[];
  credit?: PhoneCredit;
  /** What it will cost, by platform. */
  costs?: Phones["new_phone"];
  onMade(phone: Phone): void;
  /** Not there while it is all that the page has. */
  onClose?(): void;
}

/** What a workspace may have. */
const ONLY: Record<Platform, string> = {
  android: "For now your phones are Android phones.",
  ios: "For now your phones are iPhones.",
};

/** What "trusted" means (docs/adr/0003-ios-build-delivery.md, "What the owner of a Mac could still see"). */
const where = (several: boolean) =>
  `Your phone runs on a Mac that belongs to a member of ioGrid and that we have checked. Its owner could look at your ${several ? "apps" : "app"} and at what you do in ${several ? "them" : "it"}, so use no real passwords there.`;

/** To which phones he can add apps later. */
function more(whole: Platform[], all: boolean): string {
  if (all) return "You can add more apps to a phone that stays. A minute costs the same with all of them.";
  const [kind, other] = whole.includes("android") ? ["an Android phone", "An iPhone"] : ["an iPhone", "An Android phone"];
  return `You can add more apps to ${kind} that stays. A minute costs the same with all of them. ${other} has this one app and nothing else.`;
}

/** The same from a server that knows only one price for all minutes. Undefined: nobody can say it right now. */
function costOf(credit: PhoneCredit | undefined, platforms: Platform[]): string | undefined {
  const prices = platforms.map((p) => lasts(credit, p)?.price);
  if (!prices[0] || prices.includes(undefined)) return undefined;
  const costs =
    new Set(prices).size === 1
      ? `it costs ${formatGrid(prices[0])}`
      : platforms.map((p, i) => `${p === "ios" ? "an iPhone" : "an Android phone"}${i ? "" : " costs"} ${formatGrid(prices[i]!)}`).join(" and ");
  return `While it is open, ${costs} for each started minute. Paused, it costs nothing.`;
}

/** Makes a phone: its first app, a name, and whether it stays. */
export function NewPhone({ workspace, platforms, keeps, whole, credit, costs, onMade, onClose }: Props) {
  const [name, setName] = React.useState("");
  const [temporary, setTemporary] = React.useState(false);
  const id = React.useId();
  const only = platforms.length === 1 ? platforms[0]! : undefined;
  const cost = newPrice(costs, platforms, keeps) ?? costOf(credit, platforms);
  const all = platforms.every((p) => whole.includes(p));
  // What it is called without a name depends on the app, when he can have both kinds.
  const called = whole.length === 0 ? "As the app" : only && `My ${{ android: "Android phone", ios: "iPhone" }[only]}`;
  return (
    <AppForm
      workspace={workspace}
      title="New phone"
      question={all ? "Which app shall it have first?" : "Which app shall it have?"}
      takes={TAKES[only ?? "both"]}
      about={
        <>
          {whole.length > 0 && <p className="text-sm">{more(whole, all)}</p>}
          {cost && (
            <p id={`${id}-cost`} className="text-sm">
              {cost}
            </p>
          )}
          {only && <p className="text-sm text-muted-foreground">{ONLY[only]}</p>}
          <p className="text-sm text-muted-foreground">{where(whole.length > 0)}</p>
        </>
      }
      submit="Make the phone"
      doing="Making the phone"
      describedBy={cost && `${id}-cost`}
      onApp={async (app) => onMade(await makePhone(workspace, { ...app, name: name.trim(), temporary }))}
      onClose={onClose}
    >
      <div>
        <label htmlFor={`${id}-name`} className="text-sm font-medium">
          Name <span className="font-normal text-muted-foreground">(if you like)</span>
        </label>
        <Input
          id={`${id}-name`}
          value={name}
          maxLength={60}
          autoComplete="off"
          placeholder={called}
          className="mt-1.5 h-11 max-w-sm text-base sm:text-sm"
          onChange={(e) => setName(e.target.value)}
        />
      </div>

      <fieldset>
        <legend className="text-sm font-medium">How long shall it be there?</legend>
        <div className="mt-2 grid gap-2 sm:grid-cols-2">
          <label className={choice}>
            <input type="radio" name={`${id}-stays`} className="mt-0.5 h-4 w-4 accent-primary" checked={!temporary} onChange={() => setTemporary(false)} />
            <span>
              <span className="font-medium">It stays</span>
              <span className="block text-muted-foreground">Until you delete it{keeps ? ", with all that you do in it." : ". What you do in it is not saved yet."}</span>
            </span>
          </label>
          <label className={choice}>
            <input type="radio" name={`${id}-stays`} className="mt-0.5 h-4 w-4 accent-primary" checked={temporary} onChange={() => setTemporary(true)} />
            <span>
              <span className="font-medium">Temporary</span>
              <span className="block text-muted-foreground">It is gone when you pause it{keeps && ", with all that is in it"}.</span>
            </span>
          </label>
        </div>
      </fieldset>
    </AppForm>
  );
}
