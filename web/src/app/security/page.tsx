import type { Metadata } from "next";
import Link from "next/link";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";

export const metadata: Metadata = {
  title: "Security",
  description:
    "What ioGrid does today to protect customers' apps, the homes of people who share a machine, and accounts, and where to report a hole.",
};

// /security (Closes #464). Each sentence is held by a file of this repository, which
// docs/SECURITY.md names. What nobody has built or measured does not stand here.

const WHAT_WE_DO = [
  {
    h: "Builds and phones",
    body: "By invitation, customers have iOS builds made and use phones in the browser. Each of them runs in a virtual machine of its own on a Mac. It cannot reach that Mac or the home network around it, and it is deleted afterwards.",
  },
  {
    h: "The home behind a machine",
    body: "Customers' traffic that leaves through somebody's machine reaches the public internet only: never the machine, the home network or its router. Mail servers are closed too. As long as the program does not know the home's own address, nothing leaves.",
  },
  {
    h: "What comes back from a build",
    body: "The Mac can sign what it has built. One command of our tool then checks that it is what you ordered and that nobody changed it on the way.",
  },
  {
    h: "Secrets and keys",
    body: "A secret that you give to a build is encrypted on our side, goes to the one Mac that runs the build, and is deleted when the build ends. An API key that you make on this website is shown once. We store only its hash, and you can revoke it at any time.",
  },
  {
    h: "Your account",
    body: "You sign in through your mail address, so there is no password to steal. You see where you are signed in and can end each of these sessions. The wallet that gets your $GRID can be changed only in the first five minutes after a sign-in with a mail from us.",
  },
  {
    h: "Our services",
    body: "The website and the API are reached over TLS. Each of our own services runs without administrator rights, on a file system that it cannot change, and only the connections that it needs are open to it.",
  },
  {
    h: "Software from others",
    body: "Each change is checked for packages with known holes, and all packages are checked once a day. The installer compares the program with its published checksum before it installs it.",
  },
];

export default function SecurityPage() {
  return (
    <MarketingShell>
      <PageHero
        eyebrow="Security"
        title="What protects your app, your home and your account."
        subtitle="This page says what we do today. The source code is public, so you can check it."
      />
      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            What we do
          </h2>
          <dl className="mt-8 space-y-10">
            {WHAT_WE_DO.map((p) => (
              <div key={p.h}>
                <dt className="text-base font-semibold text-foreground">
                  {p.h}
                </dt>
                <dd className="mt-2 text-sm leading-relaxed text-muted-foreground">
                  {p.body}
                </dd>
              </div>
            ))}
          </dl>
          <p className="mt-10">
            <Link
              href="https://github.com/iogrid/iogrid/blob/main/docs/SECURITY.md"
              className="inline-flex items-center justify-center rounded-md border border-border bg-background px-4 py-2 text-sm font-medium text-foreground transition-colors hover:bg-muted"
            >
              Where it stands in the code
            </Link>
          </p>
        </div>
      </section>
      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <h2 className="text-xs font-medium uppercase tracking-wider text-muted-foreground">
            You have found a hole?
          </h2>
          <div className="mt-6 space-y-4 text-base leading-relaxed text-muted-foreground">
            <p>
              Write to{" "}
              <a
                href="mailto:security@iogrid.org"
                className="text-foreground underline underline-offset-2"
              >
                security@iogrid.org
              </a>{" "}
              what you did and what happened, so that we can repeat it. Please
              tell nobody else before it is repaired.
            </p>
            <p>
              Try it with your own account and your own machine only. The
              machines of others stand in their homes: leave them, and
              everybody&rsquo;s data, alone. Do not try to overload the service.
            </p>
          </div>
        </div>
      </section>
    </MarketingShell>
  );
}
