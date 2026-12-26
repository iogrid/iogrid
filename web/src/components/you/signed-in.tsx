"use client";

import * as React from "react";
import { whenOf } from "@/components/balance/words";
import { Button, Row, Rows, Section, useSay } from "@/design";
import { browserApi } from "@/lib/api";
import { protoTimestampToMillis } from "@/lib/format";
import type { ListSessionsResponse, Session } from "@/lib/types";
import { useFresh } from "@/lib/use-while-seen";

type Time = Parameters<typeof protoTimestampToMillis>[0];
type Listed = Session & { kind?: string };

/** Both spellings of the wire: snake_case first, the older one as well. */
const read = (s: Listed) => ({
  id: typeof s.id === "string" ? s.id : (s.id?.value ?? ""),
  here: Boolean(s.is_current ?? s.current),
  program: String(s.user_agent ?? s.userAgent ?? ""),
  since: protoTimestampToMillis((s.created_at ?? s.createdAt) as Time),
  used: protoTimestampToMillis((s.last_used_at ?? s.lastSeenAt) as Time),
  ends: protoTimestampToMillis(s.expires_at as Time),
  /** One of the website's own, which only the website can end. */
  web: s.kind === "web",
});
type Place = ReturnType<typeof read>;

const PROGRAMS: [RegExp, string][] = [
  [/iogrid-?d/i, "ioGrid on a Mac or PC"],
  [/Edg\//, "Edge"],
  [/OPR\/|Opera/, "Opera"],
  [/Chrome\/|CriOS\//, "Chrome"],
  [/Firefox\/|FxiOS\//, "Firefox"],
  [/Safari\//, "Safari"],
];
// The browser of an iPhone says "like Mac OS X" as well, and that of an Android phone "Linux".
const SYSTEMS: [RegExp, string][] = [
  [/iPhone|iPod/, " on an iPhone"],
  [/iPad/, " on an iPad"],
  [/Android/, " on Android"],
  [/Windows/, " on Windows"],
  [/Mac OS X|Macintosh/, " on a Mac"],
  [/Linux/, " on Linux"],
];
const of = (program: string, list: [RegExp, string][]) => list.find(([sign]) => sign.test(program))?.[1];

/** "Chrome on a Mac". */
export function programOf(program: string): string {
  const name = of(program, PROGRAMS);
  if (!name) return "An app or a program";
  return name.startsWith("ioGrid") ? name : name + (of(program, SYSTEMS) ?? "");
}

const iso = (ms: number) => new Date(ms).toISOString();

/** Where this account is open, and the way to close it there. */
export function SignedIn() {
  // The apps and programs. A browser is only listed by the website itself, which knows the one that asks.
  const { value, failed, ask } = useFresh<ListSessionsResponse>("/api/v1/account/sessions");
  const [browsers, setBrowsers] = React.useState<Listed[]>([]);
  const [mine, setMine] = React.useState("");
  const [busy, setBusy] = React.useState("");
  const [mistake, setMistake] = React.useState("");
  const say = useSay();

  const askBrowsers = React.useCallback(() => {
    fetch("/account/sessions/web-sessions", { cache: "no-store" })
      .then((r) => (r.ok ? r.json() : { sessions: [] }))
      .then((r: ListSessionsResponse) => setBrowsers(r.sessions ?? []))
      .catch(() => {});
  }, []);
  React.useEffect(() => {
    setMine(navigator.userAgent);
    askBrowsers();
  }, [askBrowsers]);

  const now = Date.now();
  const all = [...(value?.sessions ?? []), ...browsers].map(read);
  const here = all.find((p) => p.here);
  const others = all.filter((p) => !p.here && p.id && !(p.ends !== null && p.ends <= now)).sort((a, b) => (b.used ?? 0) - (a.used ?? 0));

  const end = async (place: Place) => {
    setBusy(place.id);
    setMistake("");
    const id = encodeURIComponent(place.id);
    try {
      if (place.web) {
        const res = await fetch(`/account/sessions/web-sessions?id=${id}`, { method: "DELETE" });
        if (!res.ok) throw new Error(String(res.status));
      } else {
        await browserApi().del(`/api/v1/account/sessions/${id}`);
      }
      say("Signed out there, within 15 minutes at the latest.");
    } catch {
      setMistake("That did not work: it may still be signed in. Try it again.");
    } finally {
      ask();
      askBrowsers();
      setBusy("");
    }
  };

  return (
    <Section id="sessions" title="Where I am signed in">
      <Rows label="Where I am signed in">
        <Row title="This browser" more={programOf(here?.program || mine)}>
          <span className="soft">Now</span>
        </Row>
        {others.map((place) => (
          <Row
            key={place.id}
            title={programOf(place.program)}
            more={place.used ? `Last used: ${whenOf(iso(place.used))}` : place.since ? `Since: ${whenOf(iso(place.since))}` : undefined}
          >
            <Button look="line" small about={`there: ${programOf(place.program)}`} busy={busy === place.id} onClick={() => end(place)}>
              Sign it out
            </Button>
          </Row>
        ))}
      </Rows>
      {mistake ? (
        <p role="alert" className="needs bad" style={{ marginTop: 16 }}>
          {mistake}
        </p>
      ) : null}
      {!value ? (
        <p role="status" className="soft" style={{ marginTop: 14 }}>
          {failed ? "We cannot see right now where else you are signed in. We ask again by ourselves." : "One moment, we look where else."}
        </p>
      ) : (
        <p className="soft small" style={{ marginTop: 14 }}>
          Other browsers do not stand here. Each of them is signed out by itself 30 days after its sign-in.
        </p>
      )}
    </Section>
  );
}
