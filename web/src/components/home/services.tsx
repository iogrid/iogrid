"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import type { TellMe } from "@/components/home/home";
import { SIGNS } from "@/components/home/signs";
import { SOON, VPN } from "@/content/products";
import { cn } from "@/lib/utils";
import { Button, ButtonLink, tone, useSay, Wire, type StageSide } from "@/design";
import type { HomeMac } from "@/lib/home/answer";
import { runsNow } from "@/lib/home/runs";
import { isOpen } from "@/lib/home/words";
import type { Phone } from "@/lib/phones";
import { useWorkspace } from "@/lib/use-workspace";
import { useFresh } from "@/lib/use-while-seen";
import { canAsk, COMING, SERVICES, throughMyHome, type Service, type ServiceKey } from "@/lib/services";
import { VPN_HOME, type VpnHome } from "@/lib/vpn";

interface ServicesProps {
  /** Null: they are not known. */
  macs: HomeMac[] | null;
  phones: Phone[] | null;
  left: StageSide;
  right: StageSide;
  link: (href: string) => string;
  tellMe: TellMe;
}

/** The five services as lines: what my computers give, the service, and what I get or can do next. */
export function Services({ macs, phones, left, right, link, tellMe }: ServicesProps) {
  const [asked, ask, busy] = useWishes(tellMe);
  const vpn = useFresh<VpnHome>(VPN_HOME).value;
  return (
    <ul className="svcs" aria-label="The five services">
      {(vpn?.on ? SERVICES.map(throughMyHome) : SERVICES).map((s) => {
        const Sign = SIGNS[s.key];
        const now = runsNow(s.key, macs);
        const [does, which] = s.gives;
        return (
          <li key={s.key} className={cn(s.runs && "runs")}>
            <div className={cn(tone(left.tone, left.on), "side gv")}>
              <Sign />
              <span className="tx">
                <b>{does}</b> <small>{now ?? (s.runs && !s.shares ? "is coming" : which)}</small>
              </span>
              <Wire on={!!now} soon={!s.shares} />
            </div>
            <Link className="mid" href={(s.runs ? link(s.page) : s.page) as Route}>
              <Sign />
              <span>
                <b>{s.name}</b> {s.runs ? null : <em>{COMING}</em>} <small>{s.use}</small>
              </span>
            </Link>
            <div className={cn(tone(right.tone, right.on), "side gt")}>
              <Wire on={s.key === "phones" && !!phones?.some(isOpen)} soon={!s.runs} />
              <Next service={s} phones={phones} link={link} asked={asked.includes(s.key)} busy={busy === s.key} ask={ask} />
            </div>
          </li>
        );
      })}
    </ul>
  );
}

/** The one next step of a service. What is coming cannot be bought: there is only one mail on the day it opens. */
function Next({ service, phones, link, asked, busy, ask }: { service: Service; phones: Phone[] | null; link: (href: string) => string; asked: boolean; busy: boolean; ask: (s: Service) => void }) {
  if (service.key === "phones") {
    const none = phones?.length === 0;
    return (
      <ButtonLink look="word" href={link(none ? "/phones/new" : "/phones")}>
        {none ? "Open a phone" : "My phones"}
      </ButtonLink>
    );
  }
  if (service.runs) {
    return (
      <ButtonLink look="word" href={service.page === VPN.page ? service.page : link(service.page)}>
        {service.key === "computers" ? "My programs" : service.key !== "vpn" ? "Build an app" : service.shares ? "Add a device" : "See the app"}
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
