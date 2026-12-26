"use client";

import * as React from "react";
import Link from "next/link";
import type { Route } from "next";

import { WorkspaceNotice } from "@/components/dashboard/workspace-notice";
import { Button, Details, Foot, Head, Receipt } from "@/design";
import { formatGrid } from "@/lib/grid";
import { useLate } from "@/lib/use-late";
import { useWorkspace, useWorkspaceLink } from "@/lib/use-workspace";
import { nameOf, useShop } from "./shop";
import { About } from "./orders";
import { dollars, whenOf } from "./words";

/** The receipt of one purchase. */
export function ReceiptPage({ id }: { id: string }) {
  const { id: workspace, error } = useWorkspace();
  const link = useWorkspaceLink();
  return (
    <main id="page" tabIndex={-1} className="io has-bar runs-out outline-none">
      <Head title="Receipt" back={{ href: link("/balance"), word: "Balance" }}>
        {workspace ? <One key={workspace} workspace={workspace} id={id} /> : error ? <WorkspaceNotice error={error} /> : <p className="soft">One moment.</p>}
      </Head>
      <Foot />
    </main>
  );
}

function One({ workspace, id }: { workspace: string; id: string }) {
  const { shop, failed } = useShop(workspace);
  const late = useLate(!shop && !failed);
  const link = useWorkspaceLink();
  const top = shop?.topups.find((t) => t.id === id);
  if (!shop) {
    return (
      <p role="status" className="soft" style={{ marginTop: 14 }}>
        {failed || late ? "We cannot reach ioGrid. We try again by ourselves." : "One moment."}
      </p>
    );
  }
  if (!top) {
    return (
      <p className="lead" style={{ marginTop: 14 }} data-testid="no-receipt">
        We do not find this purchase here. If you bought for a team, choose that team on your{" "}
        <Link href={link("/balance") as Route}>balance</Link> first. If it is an old one, write to us: nothing of it is lost.
      </p>
    );
  }
  const paid = BigInt(top.added) > 0n || top.state === "taken_back";
  return (
    <div style={{ maxWidth: "36rem", marginTop: "1.25rem" }} data-testid="receipt">
      <Receipt
        facts={[
          { name: "Bought", value: <span className="num">{formatGrid(top.amount)}</span> },
          paid
            ? { name: "Paid", value: `${dollars(top.price, top.currency)}, with Ping` }
            : { name: "Price", value: dollars(top.price, top.currency) },
          { name: "When", value: whenOf(top.created_at) },
          ...(paid ? [] : [{ name: "Now", value: nameOf(top) }]),
          ...(top.test ? [{ name: "Kind", value: "Test payment" }] : []),
        ]}
      />
      {top.state === "waiting" ? null : (
        <p className="soft" style={{ marginTop: 16 }}>
          <About top={top} />
        </p>
      )}
      <div className="row print" style={{ marginTop: 20 }}>
        <Button look="line" onClick={() => window.print()}>
          Save it
        </Button>
        {top.receipt ? (
          <a href={top.receipt} target="_blank" rel="noreferrer">
            Ping&rsquo;s own receipt<span className="vh"> (opens in a new tab)</span>
          </a>
        ) : null}
      </div>
      <Details title="Its number">
        <p className="addr">{top.id}</p>
      </Details>
    </div>
  );
}
