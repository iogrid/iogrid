"use client";

import * as React from "react";

import { Once } from "@/components/once";
import { ADDRESSES_OPEN } from "@/content/products";
import { Button, ButtonLink, Choice, Choices, CodeLine, Input, Row, Rows, Section, Sheet, useSay } from "@/design";
import { browserApi } from "@/lib/api";
import { formatGrid, gridUnits } from "@/lib/grid";
import { why } from "@/lib/phones";
import type { APIKey, ListAPIKeysResponse } from "@/lib/types";
import { useFresh } from "@/lib/use-while-seen";
import { useWorkspaceLink } from "@/lib/use-workspace";

import { Guides } from "./guides";

const PLACE = "/api/v1/customer/api-keys";

const FOR = { ai: "For the AI of ioGrid", programs: "For programs on computers", builds: "For builds" };
const what = ({ scope, daily_limit }: APIKey) => (scope && FOR[scope] ? `${FOR[scope]}${daily_limit ? `, at most ${formatGrid(daily_limit)} in 24 hours` : ""}. ` : "");
const madeOn = (k: APIKey) => `${what(k)}${k.prefix}, made on ${new Date(k.created_at).toLocaleDateString(undefined, { day: "numeric", month: "long", year: "numeric" })}`;

/** The keys with which a program is signed in for this workspace. Each is shown once, and ended after a question. */
export function Keys({ workspace }: { workspace: string }) {
  const say = useSay();
  const link = useWorkspaceLink();
  const { value, failed, ask } = useFresh<ListAPIKeysResponse>(`${PLACE}?${new URLSearchParams({ workspace_id: workspace })}`);
  const [name, setName] = React.useState("");
  // The key for what can be used today, and not the wide one for what is not open yet.
  const [builds, setBuilds] = React.useState(!ADDRESSES_OPEN);
  const [most, setMost] = React.useState("");
  const [busy, setBusy] = React.useState<string>();
  const [mistake, setMistake] = React.useState<string>();
  const [noAmount, setNoAmount] = React.useState<string>();
  const [made, setMade] = React.useState<APIKey>();
  const [asks, setAsks] = React.useState<APIKey>();
  // The words stay while the sheet closes.
  const last = React.useRef<APIKey>();
  if (asks) last.current = asks;

  const make = async () => {
    const label = name.trim();
    const limit = builds && most.trim() ? gridUnits(most) : undefined;
    setMistake(label ? undefined : "Give it a name first.");
    setNoAmount(limit === null || limit === 0n ? "Write an amount like 30, or nothing." : undefined);
    if (!label || limit === null || limit === 0n) return;
    setBusy("make");
    try {
      setMade(await browserApi().post<APIKey>(PLACE, { workspace_id: workspace, label, ...(builds ? { scope: "builds", daily_limit: limit?.toString() } : {}) }));
      setName("");
      setMost("");
      ask();
    } catch (e) {
      setMistake(`There is no new key. ${why(e)}`);
    }
    setBusy(undefined);
  };
  const end = async (k: APIKey) => {
    setAsks(undefined);
    setBusy(k.id);
    try {
      await browserApi().del(`${PLACE}/${k.id}?${new URLSearchParams({ workspace_id: workspace })}`);
      if (made?.id === k.id) setMade(undefined);
      say(`The key “${k.label}” is ended.`);
    } catch (e) {
      say(`The key is not ended. ${why(e)}`);
    }
    setBusy(undefined);
    ask();
  };

  const keys = value?.keys ?? [];
  return (
    <Section title="Keys">
      <p className="soft" style={{ margin: "6px 0 18px", maxWidth: "42rem" }}>
        A key signs in a program instead of you. One is for builds: it orders them, sees how much GRID is there, and makes the links to install what was built. Another one is for {ADDRESSES_OPEN ? "opening an address through a home, and for the AI of ioGrid" : "the AI of ioGrid"}.
      </p>
      {!value ? (
        <p role={failed ? "alert" : "status"} className="soft">
          {failed ? "Your keys cannot be shown right now. They go on working, and we keep asking." : "One moment."}
        </p>
      ) : keys.length === 0 ? (
        <Rows>
          <Row title="No key yet" more="One for each program or computer." />
        </Rows>
      ) : (
        <div data-testid="api-keys-list">
          <Rows label="Keys">
            {keys.map((k) => (
              <Row key={k.id} title={k.label || "Without a name"} more={madeOn(k)}>
                <Button small look="line" about={k.label} busy={busy === k.id} onClick={() => setAsks(k)}>
                  End it
                </Button>
              </Row>
            ))}
          </Rows>
        </div>
      )}
      {made?.plaintext ? (
        <div role="group" aria-label={`The key “${made.label}”`} data-testid="new-key" style={{ marginTop: 24, maxWidth: "42rem" }}>
          <p style={{ marginBottom: 10 }}>
            <b>Copy it now: we show it only once.</b> Whoever has it is signed in as this balance, so treat it like a password.
          </p>
          <Once text={made.plaintext} label="The key" then="Copied. Now give it to your program." />
          {made.scope === "builds" ? (
            <div style={{ marginTop: 14 }}>
              <p style={{ marginBottom: 6 }}>The guide says where it goes, and how the first build is ordered:</p>
              <Guides />
            </div>
          ) : null}
          <p style={{ marginTop: 10 }}>
            <Button look="word" onClick={() => setMade(undefined)}>
              I have it
            </Button>
          </p>
        </div>
      ) : null}
      <form
        style={{ margin: "24px 0 32px", maxWidth: "28rem" }}
        onSubmit={(e) => {
          e.preventDefault();
          if (!busy) void make();
        }}
      >
        <Input label="What is the new key for?" hint="A name, so that you know it again." value={name} maxLength={80} autoComplete="off" mistake={mistake} onChange={(e) => setName(e.target.value)} />
        <Choices label="What it may do" className="mt-3.5">
          <Choice name="for" value="builds" title="Order builds" more="For a repository or a tool. Your GRID pays for them." checked={builds} onChange={() => setBuilds(true)} />
          <Choice name="for" value="all" title={ADDRESSES_OPEN ? "An address through a home, and the AI" : "The AI of ioGrid"} more={ADDRESSES_OPEN ? undefined : "Not open to everybody yet."} checked={!builds} onChange={() => setBuilds(false)} />
        </Choices>
        {builds ? (
          <div style={{ marginTop: 16 }}>
            <Input
              label="The most GRID in 24 hours"
              hint="For what this key orders: each key has its own. Leave it empty, and it is as much as you have."
              inputMode="decimal"
              value={most}
              autoComplete="off"
              mistake={noAmount}
              onChange={(e) => setMost(e.target.value)}
            />
          </div>
        ) : null}
        <p style={{ marginTop: 12 }}>
          {/* Without a key it is the first step of this page. */}
          <Button type="submit" look={value && keys.length === 0 && !made ? "full" : "line"} busy={busy === "make"}>
            Make a key
          </Button>
        </p>
      </form>
      {ADDRESSES_OPEN ? (
        <div style={{ maxWidth: "42rem" }}>
          <p style={{ marginBottom: 10 }}>The program for Linux that opens an address through a home is signed in with this line. Your key stands in place of KEY. The VPN needs no key:</p>
          <CodeLine>{`iogrid login --api-key=KEY --customer-id=${workspace}`}</CodeLine>
          <p style={{ marginTop: 18 }}>
            <ButtonLink look="word" href={link("/builds/addresses")}>
              Open an address through a home
            </ButtonLink>
          </p>
        </div>
      ) : null}
      <Sheet open={!!asks} title={`End the key “${last.current?.label ?? ""}”?`} onClose={() => setAsks(undefined)}>
        <p>Within a minute, a program that has it is not let in any more. The key cannot be brought back, but you can make a new one.</p>
        {last.current?.scope === "programs" ? <p style={{ marginTop: 10 }}>What it has started goes on, and costs, until you stop it under “Computers”.</p> : null}
        {last.current?.scope === "builds" ? <p style={{ marginTop: 10 }}>What it has already begun is built to the end, and costs. What still waits is not built, and costs nothing.</p> : null}
        <div className="row" style={{ marginTop: 22 }}>
          <Button onClick={() => setAsks(undefined)}>Keep it</Button>
          <Button look="line" onClick={() => void end(last.current!)}>
            End the key
          </Button>
        </div>
      </Sheet>
    </Section>
  );
}
