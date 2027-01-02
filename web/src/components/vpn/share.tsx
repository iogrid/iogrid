"use client";

import * as React from "react";

import { Button, ButtonLink, CodeLine, Row, Switch, Tag, useSay } from "@/design";
import { Question } from "@/components/macs/parts";
import { shareYes } from "@/content/owner-yes";
import { browserApi } from "@/lib/api";
import type { HomeMac } from "@/lib/home/answer";
import { kind, osOf } from "@/lib/home/macs";
import type { ThisMac } from "@/lib/this-mac";
import { VPN_SHARES, type SharedComputer, type VpnShares } from "@/lib/vpn";

/**
 * "Share my internet" (docs/adr/0033-a-home-is-a-place-of-the-vpn.md): people at our VPN go out through the home of an
 * owner. The yes is said at the computer itself, the no from everywhere.
 */
const NAME = "Share my internet";

/** What one can choose here. The command line of the program takes every number. */
const SPEEDS = [5, 10, 20, 50, 100, 200];
const MONTHS = [50, 100, 250, 500, 1000, 5000];

export interface Sharing {
  share?: boolean;
  /** At most so many Mbit/s, for all of them together. */
  mbits?: number;
  /** At most so many GB in a month. */
  gb?: number;
}

/** The line on /connect, where the owner sits at the computer. `its`: undefined while homes are no places of the VPN. */
export function ShareSwitch({ mac, shares, may, on, onSwitch }: { mac: ThisMac; shares: VpnShares | null; may: boolean; on: boolean; onSwitch: (on: boolean) => void }) {
  const its = shares?.computers?.find((c) => c.id === mac.machine);
  // What is on can be switched off, whatever holds by now.
  if (on || (shares?.on && mac.share && its?.offered)) {
    return (
      <Row
        title={NAME}
        more={
          mac.shareAgain && !on
            ? "Off. It was on before the last update. Now you read first what it means, so it asks you once more."
            : "People at our VPN go into the internet through your home. Only if you want that."
        }
      >
        <Switch on={on} label={NAME} onSwitch={onSwitch} />
      </Row>
    );
  }
  if (!shares?.on) return <Row title="Your internet, for others" more="Not open yet. It stays off until you switch it on yourself." />;
  if (!may) {
    return (
      <Row title={NAME} more="This Mac was added for other work.">
        <Tag>Not on this one</Tag>
      </Row>
    );
  }
  return (
    <Row
      title={NAME}
      more={
        !mac.machine
          ? "Off. Connect this Mac first, then open this page again."
          : !mac.share
            ? "Off. This Mac needs the next version of the program for it, and that comes by itself."
            : its
              ? "Not where this Mac is: the law there forbids it or asks for a permit, or we do not know the country."
              : "Off. We do not know yet where this Mac is. Open this page again in some minutes."
      }
    />
  );
}

/** What the owner says yes to, with the two numbers that he can choose. */
export function ShareYes({ mac, was, now, onChange }: { mac: ThisMac; was: boolean; now: Sharing; onChange: (now: Sharing) => void }) {
  const mbits = now.mbits ?? mac.mbits ?? 20;
  const gb = now.gb ?? mac.gb ?? 100;
  const first = React.useId();
  return (
    <section aria-labelledby={first} className="card mt-5">
      <h2 id={first} className="h3">
        {was ? "Others use your internet" : "Before you share your internet"}
      </h2>
      <ul className="dots">
        {shareYes(mbits, gb).map((line) => (
          <li key={line}>{line}</li>
        ))}
      </ul>
      <div className="grid gap-4 mt-4">
        <OneNumber label="How fast, all of them together" unit="Mbit/s" all={SPEEDS} now={mbits} pick={(mbits) => onChange({ ...now, mbits })} />
        <OneNumber label="How much in a month" unit="GB" all={MONTHS} now={gb} pick={(gb) => onChange({ ...now, gb })} />
      </div>
    </section>
  );
}

function OneNumber({ label, unit, all, now, pick }: { label: string; unit: string; all: number[]; now: number; pick: (n: number) => void }) {
  const id = React.useId();
  // One that was set in the command line is among them.
  const some = all.includes(now) ? all : [...all, now].sort((a, b) => a - b);
  return (
    <div className="lab">
      <label htmlFor={id} style={{ display: "block", fontWeight: 600, marginBottom: 8 }}>
        {label}
      </label>
      <select id={id} className="inp" value={now} onChange={(e) => pick(Number(e.target.value))}>
        {some.map((n) => (
          <option key={n} value={n}>
            {n.toLocaleString("en-GB")} {unit}
          </option>
        ))}
      </select>
    </div>
  );
}

const WAITS: Record<string, string> = {
  datacenter: "It is on, and nobody comes: the address of its internet counts as one of a data center, and people ask for a home.",
  battery: "It waits until it is on its charger.",
  elsewhere: "It waits: it is not in the network in which you said yes. To share there, switch it off and on again at the computer itself.",
  lists: "It waits: our lists of dangerous sites are not there yet or too old.",
  looks: "It looks which network it is in.",
  month: "It waits for the next month: what you allow in one is used up.",
  paused: "It waits, because this computer is paused.",
  program: "It is on, and nobody comes yet: the ioGrid program there is too old for it. It gets the new one by itself.",
};

/** What to do at the computer. */
const AT_IT = {
  mac: { does: "At the Mac, press the ioGrid sign at the top of its screen, then “Choose what this Mac does for others”." },
  // The program is not on the search path there, and only an administrator reaches its folder.
  win: { does: "On it, open PowerShell as administrator and run this line:", line: '& "$env:ProgramFiles\\iogrid\\iogridd.exe" configure --share-my-internet yes' },
  linux: { does: "Run this line on it:", line: "iogridd configure --share-my-internet yes" },
} satisfies Record<string, { does: string; line?: string }>;

/** The same on the page of a computer, from every device: what goes on there, and the way to stop it. */
export function SharedLine({ mac, its, month, again }: { mac: HomeMac; its: SharedComputer; month: VpnShares["month"]; again: () => void }) {
  const say = useSay();
  const [asked, setAsked] = React.useState(false);
  const silent = mac.state === "silent";
  const on = its.state !== "off";
  const { does, line }: { does: string; line?: string } = AT_IT[osOf(mac) === "win" ? "win" : mac.mac ? "mac" : "linux"];
  const stop = () => setAsked(true);
  return (
    <>
      <div className="t1">
        <h2>Others may use my internet line</h2>
        {silent ? null : on ? <Switch on label={`${NAME}, ${mac.name}`} onSwitch={stop} /> : <Tag>{its.offered ? "Off" : "Not where it is"}</Tag>}
      </div>
      {silent ? (
        <>
          <p>It is silent, so nobody goes out through it now.</p>
          <p>
            <Button look="word" onClick={stop}>
              Keep it off when it comes back
            </Button>
          </p>
        </>
      ) : its.state === "on" ? (
        <p role="status">{its.guests === 0 ? "On. Nobody uses it just now." : its.guests === 1 ? "On. One person at our VPN uses it now." : `On. ${its.guests} people at our VPN use it now.`}</p>
      ) : its.state === "waits" ? (
        <p role="status">{WAITS[its.waits ?? ""] ?? "It is on, and waits for a moment."}</p>
      ) : its.offered ? (
        <>
          <p>People at our VPN could go into the internet through your home. Switching it on works only at the computer itself, and there you read first what it means. {does}</p>
          {line ? <CodeLine>{line}</CodeLine> : null}
        </>
      ) : (
        <p>The law there forbids it or asks for a permit, or we do not know in which country this {kind(mac)} is.</p>
      )}
      {on && !silent && month ? <p>{freeMonth(month)}</p> : null}
      {on && !silent && month?.enough ? (
        <p>
          <ButtonLink plain look="word" href="/balance/vpn">
            Take your month
          </ButtonLink>
        </p>
      ) : null}
      <Question
        open={asked}
        title={`Stop sharing your internet on ${mac.name}?`}
        points={["It ends at once, for everybody who goes out through your home now.", "You can switch it on again only at the computer itself."]}
        yes="Stop it"
        no="Go on sharing"
        call={() => browserApi().del(`${VPN_SHARES}/${mac.id}`)}
        done={() => {
          say(`Nobody goes out through ${mac.name} any more.`);
          again();
        }}
        onClose={() => setAsked(false)}
      />
    </>
  );
}

/** Whether the home was there long enough for a month of the VPN. */
function freeMonth({ minutes, needs_minutes, days, enough }: NonNullable<VpnShares["month"]>): string {
  const hours = (m: number) => Math.floor(m / 60);
  return enough
    ? "Thank you. A month of the VPN costs you nothing now, once in 30 days. You take it here or in the iPhone app."
    : `Your home was there for ${hours(minutes)} of ${hours(needs_minutes)} hours within ${days} days. After that a month of the VPN costs you nothing, once in 30 days.`;
}
