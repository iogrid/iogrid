"use client";

import * as React from "react";
import Link from "next/link";

import { Details, Row, Rows, Switch, Tag, useSay } from "@/design";
import { MAC_NEEDS } from "@/content/products";
import type { HomeMac } from "@/lib/home/answer";
import { limitOf, needs, never } from "@/lib/home/macs";
import { onMachine } from "@/lib/home/use-pauses";
import { leaves } from "@/lib/machine";
import { COUNTS_DOWN, makeRoom } from "@/lib/space";
import { OwnDevicesRow } from "@/components/vpn/at-computer";
import { CopyLine, Question } from "./parts";
import { installLine } from "./update";

const SERVICES = [
  {
    platform: "android",
    does: "android",
    name: "Android phones and builds",
    gone: "It gets no more Android phones, and builds no more Android apps.",
    gb: MAC_NEEDS.android.taken,
    takes: `Uses ${MAC_NEEDS.android.taken} GB of the disk.`,
  },
  {
    platform: "ios",
    does: "iphone",
    name: "iPhones and builds",
    gone: "It gets no more iPhones, and builds no more iPhone apps.",
    gb: MAC_NEEDS.withoutXcode.taken,
    takes: `Uses ${MAC_NEEDS.withXcode.taken} to ${MAC_NEEDS.withoutXcode.taken} GB of the disk.`,
  },
] as const;

/** Of a Mac that runs Android phones and nothing else. */
const PHONES_ALONE = {
  ...SERVICES[0],
  name: "Android phones",
  gone: "It gets no more Android phones.",
  takes: `Uses ${MAC_NEEDS.android.taken} GB of the disk, and ${MAC_NEEDS.phones.memoryInUse} GB of memory while a phone runs.`,
} as const;

/** Of a Mac that was added for some work only: nobody opens a phone on it. */
const BUILDS_ALONE = {
  android: { name: "Android builds", gone: "It builds no more Android apps." },
  ios: { name: "iPhone builds", gone: "It builds no more iPhone apps." },
} as const;

interface Service {
  platform: "android" | "ios";
  does: "android" | "iphone";
  name: string;
  gone: string;
  gb: number;
  takes: string;
}

/** What it can do, and what is on all the same: that can be switched off. */
const servicesOf = ({ about: { phonesAlone, does, only } }: HomeMac): readonly Service[] => {
  if (phonesAlone) return [PHONES_ALONE, ...SERVICES.filter((s) => s.does === "iphone" && does.iphone)];
  return only ? SERVICES.map((s) => ({ ...s, ...BUILDS_ALONE[s.platform] })) : SERVICES;
};

/** Whether the limit of this Mac leaves it that. */
const mayDo = ({ about: { only, phonesAlone } }: HomeMac, s: Service) =>
  !only || (!phonesAlone && leaves(only, s.platform === "ios" ? "IOS_BUILD" : "ANDROID_BUILD"));

/**
 * What a Mac does for others, and the way to switch it off from any device. Switching on needs the Mac itself
 * (docs/adr/0011): whoever has only the account cannot let programs of strangers run in the home of its owner.
 * A program that hears no such word shows what is on, and has no switch.
 */
export function May({ mac, again }: { mac: HomeMac; again: () => void }) {
  const say = useSay();
  const { does, hears } = mac.about;
  const limit = limitOf(mac);
  const services = servicesOf(mac);
  const could = services.filter((s) => mayDo(mac, s));
  const [asked, setAsked] = React.useState<Service | null>(null);
  // What was switched off here, until the Mac reports in without it.
  const [sent, setSent] = React.useState<string[]>([]);
  React.useEffect(() => {
    setSent((all) => (all.some((s) => !does[s as Service["does"]]) ? all.filter((s) => does[s as Service["does"]]) : all));
  }, [does]);

  // The question gives the focus back to the switch, and that takes none from now on.
  const title = React.useRef<HTMLHeadingElement>(null);
  const [presses, setPresses] = React.useState(0);
  React.useEffect(() => {
    if (presses > 0) title.current?.focus({ preventScroll: true });
  }, [presses]);

  return (
    <div data-testid="may">
      <h2 ref={title} tabIndex={-1} className="outline-none">
        What it may do
      </h2>
      {limit ? <p className="mt-2">{limit}</p> : null}
      <Rows>
        {never(mac) && mac.lacks ? (
          <Row title="Phones and app builds" more={needs(mac, mac.lacks)}>
            <Tag>Not on this one</Tag>
          </Row>
        ) : (
          services.map((s) => {
            const on = does[s.does];
            if (!on && !mayDo(mac, s)) {
              return (
                <Row key={s.platform} title={s.name}>
                  <Tag>Not on this one</Tag>
                </Row>
              );
            }
            const goes = on && sent.includes(s.does);
            const newer = mac.about.phonesAlone === "newer";
            const more = goes ? "Goes off when the last one on it has ended." : on ? `On. ${s.takes}` : `Off. ${newer ? `It needs version ${MAC_NEEDS.phones.since} of the program first.` : "You can switch it on at the Mac itself."}`;
            return (
              <Row key={s.platform} title={s.name} more={more}>
                {hears || !on ? <Switch on={on && !goes} label={s.name} disabled={!on || goes} onSwitch={() => setAsked(s)} /> : <Tag>On</Tag>}
              </Row>
            );
          })
        )}
        <OwnDevicesRow computer={mac.id} />
      </Rows>
      {mac.space && mac.state !== "full" ? (
        <p role="status" className="mt-3">
          <b>The iPhone has no room yet.</b> {makeRoom(mac.space)} {COUNTS_DOWN}
        </p>
      ) : null}
      {never(mac) || could.length === 0 ? null : (
        <>
          {/* An older program hears no switch: there is none beside it, and no word about one. */}
          <p className="small soft mt-3">
            {hears ? "You can switch it off from anywhere. Switching it on works only at the Mac, so nobody else can do it." : "Switching it on works only at the Mac, so nobody else can do it."}
          </p>
          {could.every((s) => does[s.does]) ? null : <SwitchOn mac={mac} />}
        </>
      )}
      <Question
        open={asked !== null}
        title={`Switch off ${asked?.name} on ${mac.name}?`}
        points={[
          asked?.gone,
          `An app that it builds is finished first.${mac.about.only ? "" : " An open phone is saved, and who uses it can open it again on another Mac."}`,
          `Then the Mac deletes what it has loaded for it, up to ${asked?.gb} GB.`,
          "You can switch it on again only at the Mac itself, and it then gets ready anew.",
        ]}
        yes="Switch it off"
        no="Keep it on"
        call={() => onMachine.post(mac.id, "switch-off", { platforms: [asked?.platform] })}
        done={() => {
          const s = asked!;
          setSent((all) => [...all, s.does]);
          setPresses((n) => n + 1);
          say(`${s.name}: off on ${mac.name} as soon as nobody uses it there.`);
          again();
        }}
        onClose={() => setAsked(null)}
      />
    </div>
  );
}

function SwitchOn({ mac }: { mac: HomeMac }) {
  const { older, phonesAlone } = mac.about;
  return (
    <div id="on" className="mt-4 scroll-mt-24">
      <Details title="How to switch it on" open={mac.state === "off"}>
        {phonesAlone === "newer" ? (
          <div className="grid justify-items-start gap-3">
            <p>
              First it needs version {MAC_NEEDS.phones.since} of the program. {older ? "Run this line in the Terminal of the Mac:" : "This page says when that is there for it."}
            </p>
            {older ? <CopyLine text={installLine(mac)} small /> : null}
            <p>
              Then run this in its Terminal, and choose the phones: <code>iogridd connect</code>
            </p>
          </div>
        ) : older ? (
          <div className="grid justify-items-start gap-3">
            <p>
              Run this line in the Terminal of the Mac. It asks you before anything is switched on.{" "}
              <Link href="/macs/new/get">What you agree to</Link>
            </p>
            <CopyLine text={installLine(mac, "IOGRID_IOS_RUNNER=tart ")} small />
          </div>
        ) : (
          <p>
            At the Mac, press the ioGrid sign at the top of its screen, then “Choose what this Mac does for others”. Without the sign, run this in its Terminal:{" "}
            <code>iogridd connect</code>
          </p>
        )}
      </Details>
    </div>
  );
}
