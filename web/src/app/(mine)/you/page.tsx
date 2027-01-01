import type { Metadata } from "next";

import { Place } from "@/components/phones/place";
import { DayOrNight } from "@/components/you/day-or-night";
import { MailSwitches } from "@/components/you/mail-switches";
import { SignOut } from "@/components/you/sign-out";
import { SignedIn } from "@/components/you/signed-in";
import { WaysIn } from "@/components/you/ways-in";
import { ButtonLink, Head, PLACES, Row, Rows } from "@/design";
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
        {/* What one can do is there. The way out is beside it, and is not the first thing that shines. */}
        <div className="row" style={{ marginTop: 18 }}>
          <ButtonLink small href={PLACES.home}>
            To Home
          </ButtonLink>
          <SignOut />
        </div>
      </Head>
      <section className="sec">
        <div className="two">
          <div id="mails">
            <h2>When we write to you</h2>
            <MailSwitches />
            <p className="soft small" style={{ marginTop: 10 }}>
              These always come: the code to sign in, and a word when another way in is joined or when your wallet changes.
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
