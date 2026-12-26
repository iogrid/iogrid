import type { Metadata } from "next";
import Link from "next/link";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";
import {
  CLOSED,
  GRID_PRICE,
  LINK_PRICE,
  OWNERS_ARE_PAID,
  PRODUCTS,
  TEST_NETWORK,
  label,
} from "@/content/products";

const { iosBuild } = PRODUCTS;

export const metadata: Metadata = {
  title: "iOS builds — by invitation",
  description: `iOS apps are built on real Macs, by invitation, for ${iosBuild.price}. ${TEST_NETWORK}`,
};

const DOCS = "https://github.com/iogrid/iogrid/blob/main/docs/how-to";
const BUTTON =
  "inline-flex items-center justify-center rounded-md border border-border bg-background px-4 py-2 text-sm font-medium text-foreground transition-colors hover:bg-muted";

function Section({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <section className="border-b border-border">
      <div className="mx-auto max-w-3xl space-y-4 px-6 py-16 text-base leading-relaxed text-muted-foreground">
        <h2 className="text-xs font-medium uppercase tracking-wider">{title}</h2>
        {children}
      </div>
    </section>
  );
}

export default function IosBuildPage() {
  return (
    <MarketingShell>
      <PageHero
        eyebrow={label(iosBuild)}
        title="Your iOS app, built on a real Mac."
        subtitle={`${CLOSED} The key for builds comes from us: one made on this website does not work for them.`}
      />

      <Section title="How it works">
        <p>
          One command, or the checks of your project, send the source of the app. A Mac with an
          Apple chip builds it in a virtual machine that is thrown away afterwards. You follow the
          log and download the finished app.
        </p>
        <p>
          Others can try the app in the browser, on a simulated iPhone, when you send them a link.
          Such a phone in the browser, by invitation, costs you {LINK_PRICE}.
        </p>
        <div className="flex flex-wrap gap-3">
          <Link href={`${DOCS}/submit-ios-build.md`} className={BUTTON}>
            Build an app
          </Link>
          <Link href={`${DOCS}/show-an-app-in-the-browser.md`} className={BUTTON}>
            Show it in the browser
          </Link>
        </div>
      </Section>

      <Section title="What it costs">
        <p>
          An iOS build, by invitation, costs {iosBuild.price}. It is taken from your balance. You fill
          the balance through Ping: 1 GRID costs {GRID_PRICE}. {TEST_NETWORK} A phone in the browser,
          also by invitation, has{" "}
          <Link href="/pricing" className="underline underline-offset-4">
            a price of its own
          </Link>
          .
        </p>
      </Section>

      <Section title="You have a Mac?">
        <p>{OWNERS_ARE_PAID} It builds for others only after your yes.</p>
        <Link href="/onboard" className={BUTTON}>
          Add your Mac
        </Link>
      </Section>
    </MarketingShell>
  );
}
