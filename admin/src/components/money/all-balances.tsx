"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { Button, ButtonLink, Details, Section, Trouble } from "@/design";
import { formatGrid } from "@/lib/grid";
import { useNow } from "@/lib/look";
import { ago, when } from "@/lib/words";

import { Done } from "../cases";
import { pageOf } from "../people/find";
import { useBalances } from "./balances";
import { RefundForm } from "./give";
import { RefundSheet } from "./refund";
import { WriteDown } from "./waiting-money";

/** What is there and what is held now, by the numbers of the ledger, and money to write down. */
export function AllBalances() {
  const look = useBalances();
  const now = useNow();
  const [build, setBuild] = React.useState<string | null>(null);
  const [said, setSaid] = React.useState<string | null>(null);
  const { accounts = [], open_holds: holds = [] } = look.data ?? {};
  return (
    <>
      {look.error ? <Trouble>The balances could not be loaded: {look.error}</Trouble> : null}
      {look.data === null && !look.error ? <p className="soft">They are being looked at.</p> : null}
      <div className="two rg">
        <div>
          <Section title="Balances">
            <p className="soft none">
              {look.data && accounts.length === 0 ? "No balance has had GRID yet." : "The stopped ones, then the 200 that changed last. Every other one is found on People, by its whole number or by the address of its owner."}
            </p>
            <ul className="list" aria-label="Balances">
              {accounts.map((a) => (
                <li key={a.workspace_id} className="stk1" data-testid="account">
                  <div className="w">
                    <b>
                      <Link href={pageOf({ workspace: a.workspace_id }) as Route}>{formatGrid(a.available)}</Link>
                    </b>
                    {a.frozen_at ? (
                      <span style={{ color: "var(--bad)" }}>
                        Stopped {ago(a.frozen_at, now)}: {a.frozen_why}
                      </span>
                    ) : null}
                    <span>
                      {a.reserved !== "0" ? `${formatGrid(a.reserved)} held. ` : ""}
                      {a.earned && a.earned !== "0" ? `${formatGrid(a.earned)} came in as earned. ` : ""}Changed {ago(a.updated_at, now)}.
                    </span>
                    <span className="small">{a.workspace_id}</span>
                  </div>
                  <ButtonLink small look="line" href={pageOf({ workspace: a.workspace_id })} about={`the balance ${a.workspace_id}`}>
                    Open
                  </ButtonLink>
                </li>
              ))}
            </ul>
          </Section>
        </div>
        <div>
          <Section title="What holds GRID now">
            {said ? <Done>{said}</Done> : null}
            <p className="soft none">
              {look.data && holds.length === 0
                ? "No build and no phone holds any."
                : "What a build or a phone holds until it ends, the oldest first, at most 100. After three days there is an alarm about it."}
            </p>
            <ul className="list" aria-label="What holds GRID now">
              {holds.map((h) => (
                <li key={h.build_id} className="stk1" data-testid="hold">
                  <div className="w">
                    <b>
                      {h.phone_id ? "A phone" : "A build"}, {formatGrid(h.reserved)}
                    </b>
                    <span>Since {when(h.created_at)}.</span>
                    <span className="small">{h.build_id}</span>
                  </div>
                  <Button small look="line" about={`of ${h.build_id}`} onClick={() => setBuild(h.build_id)}>
                    Give the GRID back
                  </Button>
                </li>
              ))}
            </ul>
          </Section>
          <Section title="More to do">
            <Details title="Write money down that came to our wallet">
              <WriteDown />
            </Details>
            <Details title="Give the GRID of a build back, by its number">
              <RefundForm onDone={() => void look.again()} />
            </Details>
          </Section>
        </div>
      </div>
      <RefundSheet
        build={build}
        onClose={() => setBuild(null)}
        onDone={(says) => {
          setBuild(null);
          setSaid(says);
          void look.again();
        }}
      />
    </>
  );
}
