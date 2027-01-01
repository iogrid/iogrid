"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import type { TellMe } from "@/components/home/home";
import { SIGNS } from "@/components/home/signs";
import { SOON, VPN } from "@/content/products";
import { cn } from "@/lib/utils";
import { Button, ButtonLink, useSay } from "@/design";
import type { HomeMac } from "@/lib/home/answer";
import { monthPlace, onMonth, readMonth, running, type Month, type Running } from "@/lib/month";
import { runsNow } from "@/lib/home/runs";
import { isOpen } from "@/lib/home/words";
import type { Phone } from "@/lib/phones";
import { useWorkspace } from "@/lib/use-workspace";
import { useFresh } from "@/lib/use-while-seen";
import { canAsk, COMING, SERVICES, throughMyHome, type Service, type ServiceKey } from "@/lib/services";
import { VPN_HOME, type VpnHome } from "@/lib/vpn";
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
  const [asked, ask, busy] = useWishes(tellMe);
  const month = running(useMonth(), lines);
  const vpn = useFresh<VpnHome>(VPN_HOME).value;
  return (
    <ul className="svcs" aria-label="The five services">
      {(vpn?.on ? SERVICES.map(throughMyHome) : SERVICES).map((s) => {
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
                <Next service={s} phones={phones} link={link} asked={asked.includes(s.key)} busy={busy === s.key} ask={ask} />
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
function Next({ service, phones, link, asked, busy, ask }: { service: Service; phones: Phone[] | null; link: (href: string) => string; asked: boolean; busy: boolean; ask: (s: Service) => void }) {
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
  if (!canAsk(service)) return null;
  return asked ? (
    <span className="told">We write to you</span>
  ) : (
    <Button look="word" about={SOON[service.soon].opens} busy={busy} onClick={() => ask(service)}>
      Tell me when
    </Button>
  );
}

/** What somebody asked to be told of. The list is with ioGrid; this browser only remembers it, for each person apart. */
function useWishes(tellMe: TellMe): [ServiceKey[], (s: Service) => void, ServiceKey | null] {
  const say = useSay();
  const { person } = useWorkspace();
  const place = `iogrid-tell-me:${person ?? ""}`;
  const [asked, setAsked] = React.useState<ServiceKey[]>([]);
  const [busy, setBusy] = React.useState<ServiceKey | null>(null);
  React.useEffect(() => {
    try {
      const kept: unknown = JSON.parse(window.localStorage.getItem(place) ?? "[]");
      setAsked(Array.isArray(kept) ? SERVICES.map((s) => s.key).filter((key) => kept.includes(key)) : []);
    } catch {
      // Then he is asked once more, and the list has him once all the same.
    }
  }, [place]);
  const ask = async (s: Service) => {
    if (busy || !canAsk(s)) return;
    setBusy(s.key);
    const form = new FormData();
    form.set("what", s.soon);
    const told = await tellMe(form).catch(() => null);
    setBusy(null);
    if (!told?.mail) return say(told?.problem ?? "This does not work just now. Try it again in a minute.");
    const all = [...asked, s.key];
    setAsked(all);
    try {
      window.localStorage.setItem(place, JSON.stringify(all));
    } catch {
      // It is written down with ioGrid.
    }
    say(`One mail to ${told.mail} on the day it opens. Nothing else.`);
  };
  return [asked, (s) => void ask(s), busy];
}
