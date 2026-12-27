import type { Metadata } from "next";

import { count, howMany, SERVICES } from "@/content/services";
import { ButtonLink } from "@/design";
import { auth } from "@/lib/auth";
import { hasSession } from "@/lib/has-session";
import { Outside } from "@/outside/frame";
import { ServiceCards } from "@/outside/network";

export const metadata: Metadata = {
  title: "What you can use",
  description: "On people’s own computers. Today, by invitation: phones and app builds. Coming: computers, AI models and a VPN.",
};

/** /use: all services as equal cards, each with how far it is. Whoever is signed in gets to his own pages from here. */
export default async function UsePage() {
  const mine = (await hasSession()) && !!(await auth())?.user;
  const [today, coming] = howMany();
  return (
    <Outside>
      <section className="head">
        <div className="in1">
          <h1>{count(SERVICES.length)} things to use.</h1>
          <p className="lead" style={{ marginTop: 14 }}>
            Each of them runs on somebody’s own computer. {today} {coming}
          </p>
        </div>
      </section>
      <section className="sec" style={{ paddingTop: 0 }}>
        <ServiceCards as="h2" mine={mine} />
        <p style={{ marginTop: 44 }}>
          <ButtonLink href="/macs/new" look="line">
            Share a computer
          </ButtonLink>
        </p>
      </section>
    </Outside>
  );
}
