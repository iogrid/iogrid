import type { Metadata } from "next";

import { Place } from "@/components/phones/place";
import { DayOrNight } from "@/components/you/day-or-night";
import { SignOut } from "@/components/you/sign-out";
import { SignedIn } from "@/components/you/signed-in";
import { WaysIn } from "@/components/you/ways-in";
import { ButtonLink, Head, Row, Rows } from "@/design";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "You" };

/** Whoever signs in with a code has told us no name: "jane.doe@…" is "Jane Doe". */
const nameOf = (email: string) =>
  email
    .split("@")[0]
    .split(/[._-]+/)
    .filter(Boolean)
    .map((part) => part[0].toUpperCase() + part.slice(1))
    .join(" ");

/** /you: who I am here, how I sign in and where I am signed in, on one page. */
export default async function YouPage() {
  const { name, email } = await signedIn("/you");
  return (
    <Place>
      <Head title={name || nameOf(email ?? "") || "You"} lead={email}>
        <SignOut />
      </Head>
      <section className="sec">
        <div className="two">
          <div id="mails">
            <h2>When we write to you</h2>
            <Rows label="When we write to you">
              <Row title="To sign in" more="Each time you ask for a code." />
              <Row title="When another way in is joined" more="For example Google, once you sign in with it." />
              <Row title="When your wallet changes" more="It was connected, undone or disconnected." />
            </Rows>
            <p className="soft small" style={{ marginTop: 14 }}>
              We write no mail about your earnings, and none with news of ioGrid.
            </p>
          </div>
          <div id="look">
            <h2>Day or night</h2>
            <DayOrNight />
            <h2 style={{ marginTop: 44 }}>More</h2>
            <Rows label="More">
              <Row title="Builds and keys" more="For your tools: they build apps and put them on your phones.">
                <ButtonLink look="line" small href="/builds" about="at builds and keys">
                  Look
                </ButtonLink>
              </Row>
              <Row title="My team" more="Others use your balance with you, or you use theirs.">
                <ButtonLink look="line" small href="/you/team" about="at my team">
                  Look
                </ButtonLink>
              </Row>
              <Row title="Delete my account" more="It goes in seven days, and until then you can keep it.">
                <ButtonLink look="line" small href="/you/leave" about="at deleting my account">
                  Look
                </ButtonLink>
              </Row>
            </Rows>
          </div>
        </div>
      </section>
      <WaysIn />
      <SignedIn />
    </Place>
  );
}
