import type { Metadata } from "next";

import { IdentifiersPanel } from "@/app/account/identifiers/panel";
import { ProfileCard } from "@/app/account/profile-card";
import { SessionsPanel } from "@/app/account/sessions/panel";
import { Page } from "@/components/layout/frame";
import { ThemeToggle } from "@/components/theme-toggle";
import { ButtonLink } from "@/design";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "You" };

const Part = ({ id, title, lead, children }: { id: string; title: string; lead?: string; children: React.ReactNode }) => (
  <section id={id} aria-labelledby={`${id}-title`} className="mt-12 scroll-mt-24">
    <h2 id={`${id}-title`} className="font-display text-2xl font-bold">
      {title}
    </h2>
    {lead ? <p className="mb-4 mt-1 text-muted-foreground">{lead}</p> : null}
    {children}
  </section>
);

/** /you: who I am here, how I sign in and where I am signed in, on one page. */
export default async function YouPage() {
  const { name, email, image } = await signedIn("/you");
  return (
    <Page
      title="You"
      actions={
        <div className="row" style={{ marginTop: 20 }}>
          <ButtonLink look="line" small href="/builds">
            Keys for your tools
          </ButtonLink>
        </div>
      }
    >
      <ProfileCard name={name ?? ""} email={email ?? ""} image={image ?? null} />
      <Part id="look" title="Day or night">
        <div className="mt-2 flex items-center gap-3">
          <ThemeToggle />
          <span className="text-muted-foreground">Light, dark, or as your computer has it.</span>
        </div>
      </Part>
      <Part id="identifiers" title="How you sign in" lead="Addresses and accounts that open ioGrid for you.">
        <IdentifiersPanel />
      </Part>
      <Part id="sessions" title="Where you are signed in" lead="Every browser and program that is signed in to your account.">
        <SessionsPanel />
      </Part>
      <Part id="mails" title="What we write to you">
        <ul className="mt-2 list-disc space-y-1 pl-5">
          <li>A mail to sign in, each time you ask for one.</li>
          <li>A mail when another way to sign in, for example Google, is joined to your account.</li>
        </ul>
        <p className="mt-2 text-muted-foreground">We write no mail about your earnings, a change of your wallet, or news of ioGrid.</p>
      </Part>
      <Part id="delete" title="Delete your account">
        <p className="mt-2 max-w-prose">
          You cannot do this on the website yet. Write to{" "}
          <a href="mailto:support@iogrid.org" className="underline">
            support@iogrid.org
          </a>{" "}
          from the address of your account, and we delete it for you. That cannot be undone.
        </p>
      </Part>
    </Page>
  );
}
