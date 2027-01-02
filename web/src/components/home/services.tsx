"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import type { TellMe } from "@/components/home/home";
import { SIGNS } from "@/components/home/signs";
import { SOON, VPN, type SoonKey } from "@/content/products";
import { cn } from "@/lib/utils";
import { Button, ButtonLink, useSay } from "@/design";
import type { HomeMac } from "@/lib/home/answer";
import { monthPlace, onMonth, readMonth, running, type Month, type Running } from "@/lib/month";
import { runsNow } from "@/lib/home/runs";
import { isOpen } from "@/lib/home/words";
import type { Phone } from "@/lib/phones";
import { useWorkspace } from "@/lib/use-workspace";
import { useFresh } from "@/lib/use-while-seen";
import { useWishes } from "@/lib/use-wishes";
import { canAsk, COMING, SERVICES, throughMyHome, withoutIPhones, type Service, type ServiceKey } from "@/lib/services";
import { VPN_HOME, type VpnHome } from "@/lib/vpn";
import { useWallet } from "@/lib/wallet";
import { Shot } from "@/outside/cards";
import { Picture } from "@/outside/pictures";
import { PlaceList } from "@/outside/world/world";

interface ServicesProps {
  /** Null: they are not known. */
  macs: HomeMac[] | null;
  phones: Phone[] | null;
  /** What has gone in and out of the balance that this page is about. */
  lines: readonly { kind: string; at: string }[];
  link: (href: string) => string;
  tellMe: TellMe;
}

/** What one can do with it today. What is coming has nothing here. */
const CAN: Partial<Record<ServiceKey, readonly string[]>> = {
  phones: ["Bring my own app as a file", "Find it again as I left it", "Paused, its minutes cost nothing"],
  builds: ["For the iPhone and for Android", "Try it in a phone right after", "Pay only for its minutes"],
  vpn: ["Extra privacy, with a second stop", "Leaves out ads and dangerous sites"],
};

/** The five services as cards: what I get, what I can do with it now, and what my own computers do for it. */
export function Services({ macs, phones, lines, link, tellMe }: ServicesProps) {
  const wish = useWish(tellMe);
  const month = running(useMonth(), lines);
  const vpn = useFresh<VpnHome>(VPN_HOME).value;
  // Which phones are open is another answer for each account. Until it is there nothing is taken back.
  const kinds = useWallet().phones?.platforms;
  const onlyAndroid = kinds?.includes("android") && !kinds.includes("ios");
  return (
    <ul className="svcs" aria-label="The five services">
      {SERVICES.map((one) => (vpn?.on ? throughMyHome(one) : one)).map((one) => (onlyAndroid ? withoutIPhones(one) : one)).map((s) => {
        const Sign = SIGNS[s.key];
        const now = runsNow(s.key, macs);
        const open = s.key === "phones" ? (phones?.filter(isOpen).length ?? 0) : 0;
        const [does, which] = s.gives;
        const can = CAN[s.key];
        return (
          <li key={s.key} className={cn("svc", `is-${s.key}`, s.runs && "runs")}>
            <div className="tx">
              <Link className="mid" href={(s.runs ? link(s.page) : s.page) as Route}>
                <Sign />
                <span>
                  <b>{s.name}</b> {s.runs ? null : <em>{COMING}</em>} <small>{s.use}</small>
                </span>
              </Link>
              {can ? (
                <ul className="can">
                  {s.key === "vpn" && month ? <li className="on">{ofMonth(month)}</li> : null}
                  {open ? <li className="on">{open === 1 ? "One is open now" : `${open} are open now`}</li> : null}
                  {can.map((one) => (
                    <li key={one}>{one}</li>
                  ))}
                </ul>
              ) : null}
              {s.key === "vpn" ? <PlaceList most={6} /> : null}
              {s.key === "vpn" && month ? (
                <div className="row">
                  {/* That page has a policy of its own, and a browser takes one only with a page that it loads. */}
                  <ButtonLink plain look="line" small href={link("/balance/vpn")}>
                    My month
                  </ButtonLink>
                  <Link className="txt" href={(s.page === VPN.page ? s.page : link(s.page)) as Route}>
                    {s.shares ? "Add a device" : "See the VPN"}
                  </Link>
                </div>
              ) : (
                <Next service={s} phones={phones} link={link} wish={wish} />
              )}
            </div>
            {s.key === "vpn" ? <Shot of="app-on" says="The app on an iPhone, online in California" /> : <Picture of={s.key} />}
            <p className={cn("gv", now && "on")}>
              <b>{does}</b> <small>{now ?? (s.runs && !s.shares ? "is coming" : which)}</small>
            </p>
          </li>
        );
      })}
    </ul>
  );
}

/** The month of the VPN that this browser keeps for the person and the balance. */
function useMonth(): Month | null {
  const { id, person } = useWorkspace();
  const place = id && person ? monthPlace(person, id) : "";
  const [month, setMonth] = React.useState<Month | null>(null);
  React.useEffect(() => {
    const read = () => setMonth(place ? readMonth(place) : null);
    read();
    return onMonth(place, read);
  }, [place]);
  return month;
}

/** It lasts longer when it was not used on the day it was paid: only a device knows that, so "at least". */
function ofMonth({ until, over, here }: Running): string {
  if (over) return "My month may be over";
  const day = until && new Date(until).toLocaleDateString("en-GB", { day: "numeric", month: "long" });
  const paid = `${here ? "My" : "A"} month is paid${day ? `, at least until ${day}` : ""}`;
  return here ? paid : `${paid}. Its code is in the browser that paid it`;
}

/** The one next step of a service. What is coming cannot be bought: there is only one mail on the day it opens. */
function Next({ service, phones, link, wish }: { service: Service; phones: Phone[] | null; link: (href: string) => string; wish: ReturnType<typeof useWish> }) {
  if (service.key === "phones") {
    const none = phones?.length === 0;
    return (
      <ButtonLink look="line" small href={link(none ? "/phones/new" : "/phones")}>
        {none ? "Open a phone" : "My phones"}
      </ButtonLink>
    );
  }
  if (service.runs) {
    return (
      <ButtonLink look="line" small href={service.page === VPN.page ? service.page : link(service.page)}>
        {service.key === "computers" ? "My programs" : service.key !== "vpn" ? "Build an app" : service.shares ? "Add a device" : "See the VPN"}
      </ButtonLink>
    );
  }
  if (!canAsk(service) || !wish.settled) return null;
  const { soon } = service;
  const asked = wish.has(soon);
  // One button for both, so that whoever is on it with the keyboard stays there.
  return (
    <div className="row">
      {asked ? <span className="told">We write to you</span> : null}
      <Button look="word" about={SOON[soon].opens} busy={wish.busy === soon} onClick={() => (asked ? wish.takeBack : wish.ask)(soon)}>
        {asked ? "Do not write to me" : "Tell me when"}
      </Button>
    </div>
  );
}

/** One step at a time with what somebody waits for, and what came of it in words. */
function useWish(tellMe: TellMe) {
  const say = useSay();
  const { has, settled, wrote, takeBack } = useWishes();
  const [busy, setBusy] = React.useState<SoonKey | null>(null);
  const step = async (what: SoonKey, go: () => Promise<string>) => {
    if (busy) return;
    setBusy(what);
    say(await go().catch(() => "This does not work just now. Try it again in a minute."));
    setBusy(null);
  };
  return {
    has,
    settled,
    busy,
    ask: (what: SoonKey) =>
      void step(what, async () => {
        const form = new FormData();
        form.set("what", what);
        const { mail, problem } = await tellMe(form);
        if (!mail) return problem ?? Promise.reject();
        wrote(what);
        return `One mail to ${mail} on the day it opens. Nothing else.`;
      }),
    takeBack: (what: SoonKey) =>
      void step(what, async () => {
        await takeBack(what);
        return `No mail when ${SOON[what].opens}.`;
      }),
  };
}
