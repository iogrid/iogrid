"use client";

import * as React from "react";

import { Button, Details, Facts, Machine, Trouble } from "@/design";
import { hostInfoLines } from "@/lib/host-info";
import { ago, count, when } from "@/lib/words";

import { type About, Cases, type Standing } from "../standing";
import { already, AnswerSheet, type Kind } from "./answer";
import { idOf, type Mac, type MacList, MOST_MACS, nameOf, type Program, waiting } from "./macs";

const DAY = 86_400_000;
const FIVE_MINUTES = 300_000;
/** So much memory a Mac needs, in MiB: with less than 16 GB it runs Android phones and nothing else. */
const MEMORY = 8 * 1024;

/** The owners who wait for our yes, the longest first. We promise an answer within a day. */
export const NEW_MACS: About<MacList, Mac> = {
  rows: ({ macs }) => waiting(macs),
  key: idOf,
  gone: (mac, { macs, more }) =>
    already("yes", macs.find((m) => idOf(m) === idOf(mac))) ?? `${nameOf(mac)} does not ${more ? "stand in this part of the list" : "wait"} any more.`,
};

export function NewMacs({ list, programs, now }: { list: Standing<MacList, Mac>; programs?: Program[]; now: number }) {
  const { look, say } = list;
  const [ask, setAsk] = React.useState<{ mac: Mac; kind: Kind } | null>(null);
  const macs = look.data?.macs ?? [];
  return (
    <>
      {look.error ? <Trouble>The Macs could not be loaded, so somebody may wait: {look.error}</Trouble> : null}
      {look.data?.more ? (
        <Trouble>There are more machines than these {MOST_MACS}. Who of the others waits does not stand here.</Trouble>
      ) : null}
      <Cases list={list} testId="new-mac">
        {(mac) => (
          <>
            <h3 className="withos">
              <Machine platform={mac.hostInfo?.platform} name={nameOf(mac)} model={mac.hostInfo?.model} />
              {nameOf(mac)}
            </h3>
            <Asked at={mac.buildCheck!.askedAt!} now={now} />
            <MacFacts mac={mac} all={macs} program={programs?.find((p) => p.provider_id === idOf(mac))} now={now} />
            <div className="row">
              <Button small about={`: ${nameOf(mac)}`} onClick={() => setAsk({ mac, kind: "yes" })}>
                Let it work
              </Button>
              <Button small look="line" about={`: ${nameOf(mac)}`} onClick={() => setAsk({ mac, kind: "no" })}>
                Not yet, and why
              </Button>
            </div>
          </>
        )}
      </Cases>
      <AnswerSheet
        ask={ask}
        onClose={() => setAsk(null)}
        onDone={(says) => {
          say(idOf(ask!.mac), says);
          setAsk(null);
          void look.again();
        }}
      />
    </>
  );
}

function Asked({ at, now }: { at: string; now: number }) {
  const until = Date.parse(at) + DAY;
  return (
    <p className="soft small">
      Asked {ago(at, now)}.{" "}
      {until > now ? (
        `We promised an answer until ${when(until)}.`
      ) : (
        <b style={{ color: "var(--bad)" }}>We promised an answer until {when(until)}.</b>
      )}
    </p>
  );
}

/** What we really know of a machine: what it says of itself, and what our own services have about it. */
export function MacFacts({ mac, all, program, now }: { mac: Mac; all: Mac[]; program?: Program; now: number }) {
  const host = mac.hostInfo;
  const [system, hardware] = hostInfoLines(host && { ...host, daemonVersion: undefined });
  const memory = Number(host?.totalMemoryMib ?? 0);
  const owner = mac.ownerUserId?.value;
  const others = all.filter((m) => owner && m.ownerUserId?.value === owner && m !== mac && !m.removedAt);
  const mayWork = others.filter((m) => m.buildCheck?.checked).length;
  const heard = Date.parse(mac.lastSeenAt ?? "");
  const wanted = program?.wanted?.version;
  return (
    <>
      <Facts
        facts={[
          hardware && { name: "Chip and memory", value: hardware, bad: memory > 0 && memory < MEMORY },
          system && { name: "System", value: system },
          host?.daemonVersion && {
            name: "Version of ioGrid",
            value: wanted && wanted !== host.daemonVersion ? `${host.daemonVersion}, it should have ${wanted}` : host.daemonVersion,
            bad: !!wanted && wanted !== host.daemonVersion,
          },
          { name: "Last heard", value: ago(mac.lastSeenAt, now), bad: !(now - heard < FIVE_MINUTES) },
          owner && {
            name: "Its owner",
            value: others.length
              ? `has ${count(others.length, "other Mac")} here, ${mayWork === 0 ? "none" : mayWork} of them may work`
              : "has no other Mac here",
          },
        ].map((fact) => fact || null)}
      />
      <Details title="More of it">
        <Facts
          facts={[
            { name: "Added", value: when(mac.registeredAt) },
            mac.buildCheck?.termsVersion
              ? { name: "Its owner accepted the terms of", value: mac.buildCheck.termsVersion }
              : null,
            { name: "Number of the Mac", value: idOf(mac) },
            owner ? { name: "Number of its owner", value: owner } : null,
          ]}
        />
      </Details>
    </>
  );
}
