import Link from "next/link";
import type { Route } from "next";
import * as React from "react";

import { ButtonLink, Out, Row, Rows } from "@/design";
import { MAX_DAY, SOON, SOON_KEYS, TEST_MONEY, type SoonKey, VPN } from "@/content/products";
import { androidVpnDownloadUrl, macVpnDownloadUrl } from "@/lib/hosts";
import { PriceBox } from "./price-box";

const HOW = "https://github.com/iogrid/iogrid/blob/main/docs/how-to";

/** The heading of a page, or of a part of one. */
const Title = ({ page, className, children }: { page?: boolean; className?: string; children: React.ReactNode }) =>
  page ? <h1 className={className ?? "h1"}>{children}</h1> : <h2 className={className ?? "h1"}>{children}</h2>;

/** What a phone costs, by the hour. `page`: it is the first thing on its page. */
export const WhatAPhoneCosts = ({ page }: { page?: boolean }) => (
  <section className="sec" id="price">
    <div className="two">
      <div>
        <Title page={page}>What a phone costs</Title>
        <p className="lead" style={{ marginTop: 14 }}>
          0.5 GRID for each of the first 20 minutes of its day, then 0.01. By invitation.
        </p>
        <div className="rings" aria-hidden="true">
          {Array.from({ length: 20 }, (_, i) => (
            <Out key={i} />
          ))}
          <i className="rest" />
        </div>
        <p className="small soft" style={{ marginTop: 12 }}>
          Each dot is a minute for 0.5. Its day lasts 24 hours, from the first minute that you pay. Then it begins anew.{" "}
          <b style={{ color: "var(--ink)" }}>Never more than {MAX_DAY} GRID a day.</b>
        </p>
      </div>
      <PriceBox />
    </div>
    <Rows>
      <Row
        title="While it is paused"
        more="The minutes stop. What it keeps costs 0.1 GRID a day for each GB, open or paused. When your GRID are used up, it is kept at least 30 days for nothing."
      />
      <Row title="When you show your app to others" more="Always 0.5 GRID for each minute they use. They pay nothing." />
      <Row title="When it opens" more="Its start costs nothing. You pay from the minute it is there until you press Pause." />
      <Row title="When ioGrid builds an app" more="By invitation, 0.5 GRID a minute, usually 10 to 30 minutes." />
    </Rows>
  </section>
);

/** What is not open yet, and "Tell me when". */
export const SoonRows = () => (
  <Rows>
    {SOON_KEYS.map((key: SoonKey) => (
      <Row key={key} title={SOON[key].name} more={SOON[key].what}>
        <ButtonLink href={`/soon/${key}`} look="line" small about={SOON[key].opens}>
          Tell me when
        </ButtonLink>
      </Row>
    ))}
  </Rows>
);

const all = (names: string[]) => new Intl.ListFormat("en-GB").format(names);
/** Besides the iPhone, and without an invitation. */
const withVpn = () => [macVpnDownloadUrl() && "Mac", androidVpnDownloadUrl() && "Android phone"].filter(Boolean);

export const WhatWorksToday = ({ page }: { page?: boolean }) => (
  <section className="sec">
    <div className="two">
      <div>
        <Title page={page}>What works today</Title>
        <Rows>
          <Row mark="in" title={`The VPN on your ${all(["iPhone", ...withVpn()])}`} more={`Online from another country with one tap. ${VPN.freeGB} GB a month are free.`}>
            {page ? (
              <Link className="txt" href={VPN.page as Route}>
                See it
              </Link>
            ) : null}
          </Row>
          <Row mark="in" title="A phone in your browser" more="Android opens in about 40 seconds, an iPhone in 2 to 3 minutes." />
          <Row mark="in" title="Showing your app to others" more="With a link, without an account.">
            {page ? <How to="show-an-app-in-the-browser" about="to show an app" /> : null}
          </Row>
          <Row mark="in" title="Building iPhone and Android apps" more="On a Mac of the network, ordered by your tool.">
            {page ? <How to="submit-ios-build" about="to order a build" /> : null}
          </Row>
          <Row mark="in" title="Earning with a Mac" more="With an Apple chip and 16 GB of memory or more, or 8 GB for Android phones alone." />
        </Rows>
        <p className="soft small" style={{ marginTop: 16 }}>
          {withVpn().length ? `The VPN on ${all(withVpn().map((name) => `${name === "Mac" ? "a" : "an"} ${name}`))} is open for everybody, the rest is by invitation.` : "All of it by invitation."} {TEST_MONEY}
        </p>
      </div>
      <div>
        <h2 className="h1">What is not open yet</h2>
        <SoonRows />
      </div>
    </div>
  </section>
);

const How = ({ to, about }: { to: string; about: string }) => (
  <Link className="txt" href={`${HOW}/${to}.md` as Route}>
    How<span className="vh"> {about}</span>
  </Link>
);
