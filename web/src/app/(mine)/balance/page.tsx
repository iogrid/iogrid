import type { Metadata } from "next";

import { Billing } from "@/app/customer/billing/billing";
import { Page } from "@/components/layout/frame";
import { ButtonLink } from "@/design";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Balance" };

/** /balance: what I have, buying more, sending it, and what came in and went out. */
export default async function BalancePage() {
  const { id } = await signedIn("/balance");
  return (
    <Page
      title="My balance"
      lead="What you have, buying more, and what came in and went out."
      choice
      actions={
        <div className="row" style={{ marginTop: 20 }}>
          <ButtonLink look="line" small href="/balance/earned">
            What my Macs earned
          </ButtonLink>
          <ButtonLink look="line" small href="/balance/used">
            What I used, day by day
          </ButtonLink>
          <ButtonLink look="word" href="/balance/wallets">
            My wallets
          </ButtonLink>
        </div>
      }
    >
      <Billing person={id} />
    </Page>
  );
}
