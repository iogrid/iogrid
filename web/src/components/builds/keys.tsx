"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { Once } from "@/components/once";
import { Button, ButtonLink, CodeLine, Input, Row, Rows, Section, Sheet, useSay } from "@/design";
import { browserApi } from "@/lib/api";
import { why } from "@/lib/phones";
import type { APIKey, ListAPIKeysResponse } from "@/lib/types";
import { useFresh } from "@/lib/use-while-seen";
import { useWorkspaceLink } from "@/lib/use-workspace";

const PLACE = "/api/v1/customer/api-keys";

const FOR = { ai: "For the AI of ioGrid", programs: "For programs on computers" };
const madeOn = ({ prefix, scope, created_at }: APIKey) => `${scope && FOR[scope] ? `${FOR[scope]}. ` : ""}${prefix}, made on ${new Date(created_at).toLocaleDateString(undefined, { day: "numeric", month: "long", year: "numeric" })}`;

/** The keys with which a program is signed in for this workspace. Each is shown once, and ended after a question. */
export function Keys({ workspace }: { workspace: string }) {
  const say = useSay();
  const link = useWorkspaceLink();
  const { value, failed, ask } = useFresh<ListAPIKeysResponse>(`${PLACE}?${new URLSearchParams({ workspace_id: workspace })}`);
  const [name, setName] = React.useState("");
  const [busy, setBusy] = React.useState<string>();
  const [mistake, setMistake] = React.useState<string>();
  const [made, setMade] = React.useState<APIKey>();
  const [asks, setAsks] = React.useState<APIKey>();
  // The words stay while the sheet closes.
  const last = React.useRef<APIKey>();
  if (asks) last.current = asks;

  const make = async () => {
    const label = name.trim();
    if (!label) return setMistake("Give it a name first.");
    setBusy("make");
    setMistake(undefined);
    try {
      setMade(await browserApi().post<APIKey>(PLACE, { workspace_id: workspace, label }));
      setName("");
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
        A key signs in a program instead of you. Those that you make here are for the program of the VPN, which some people test, and for the AI of ioGrid. A key that orders builds comes from us:{" "}
        <Link href={"/help" as Route}>write to us</Link>.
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
        <p style={{ marginTop: 12 }}>
          <Button type="submit" look="line" busy={busy === "make"}>
            Make a key
          </Button>
        </p>
      </form>
      <div style={{ maxWidth: "42rem" }}>
        <p style={{ marginBottom: 10 }}>The program of the VPN for Linux is signed in with this line. Your key stands in place of KEY:</p>
        <CodeLine>{`iogrid login --api-key=KEY --customer-id=${workspace}`}</CodeLine>
        <p style={{ marginTop: 18 }}>
          <ButtonLink look="word" href={link("/builds/addresses")}>
            Open an address through a home
          </ButtonLink>
        </p>
      </div>
      <Sheet open={!!asks} title={`End the key “${last.current?.label ?? ""}”?`} onClose={() => setAsks(undefined)}>
        <p>Within a minute, a program that has it is not let in any more. The key cannot be brought back, but you can make a new one.</p>
        {last.current?.scope === "programs" ? <p style={{ marginTop: 10 }}>What it has started goes on, and costs, until you stop it under “Computers”.</p> : null}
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
