import type { Metadata, Route } from "next";
import Link from "next/link";

import { MAX_DAY, OWNER_PERCENT, ownerDay, TEST_MONEY, VPN, VPN_PRICE } from "@/content/products";
import { Receipt } from "@/design";
import { isClosed } from "@/lib/closed";
import { ask, MY } from "@/lib/door";
import { Outside } from "@/outside/frame";
import { WhatAPhoneCosts } from "@/outside/sections";

export const metadata: Metadata = {
  title: "Prices",
  description: `By invitation: a phone in your browser costs 0.5 GRID a minute for the first 20 minutes of its day, then 0.01, and never more than ${MAX_DAY} a day. ${TEST_MONEY}`,
};

export default function PricesPage() {
  const closed = isClosed();
  return (
    <Outside>
      <div className="page-top" />
      <WhatAPhoneCosts page />
      <section className="sec">
        <div className="two">
          <h2 className="h1">What a Mac earns</h2>
          <div>
            <p className="lead">{OWNER_PERCENT}{"\u00a0"}% of what people pay for it, by invitation. When nobody needs it, nothing.</p>
            <div style={{ marginTop: 14 }}>
              <Receipt
                facts={[
                  { name: "One person, one hour", value: `${ownerDay(60)} GRID` },
                  { name: "One person, all day", value: `${ownerDay(24 * 60)} GRID` },
                  { name: "An app build, each minute", value: "0.43 GRID" },
                  { name: "What a paused phone keeps", value: "nothing, it is not on your Mac" },
                ]}
              />
            </div>
            <p style={{ marginTop: 22 }}>
              <Link href={(closed ? ask("mac") : MY.newMac) as Route}>
                {closed ? "Ask for an invitation with my Mac" : "Share my Mac"}
              </Link>
            </p>
          </div>
        </div>
        <div className="two" style={{ marginTop: 44 }}>
          <h2 className="h1">What the VPN costs</h2>
          <div>
            <p className="lead">{VPN_PRICE}.</p>
            <p style={{ marginTop: 14 }}>
              You sign in on your Mac, and get {VPN.start} GRID once. Every other device has {VPN.freeGB} GB a month without a sign-in, until it has one too. <Link href={VPN.page as Route}>See the VPN</Link>
            </p>
          </div>
        </div>
        <p className="soft small" style={{ marginTop: 44 }}>
          1 GRID stands for 0.08 dollars. {TEST_MONEY}
        </p>
      </section>
    </Outside>
  );
}
