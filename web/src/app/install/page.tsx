import Link from "next/link";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";
import { CLOSED } from "@/content/products";
import { apiUrl, macDownloadUrl, siteUrl } from "@/lib/hosts";
import { installCommand, SYSTEMS, type SystemId } from "@/lib/pairing";

/**
 * /install — what the install command does, for people who are not signed in.
 * The command itself, with its code, comes from /onboard.
 */
export const metadata = {
  title: { absolute: "Install iogrid — Mac, Windows and Linux" },
  description:
    "Add a Mac, Linux or Windows machine to iogrid with one command: sign in, copy the command, run it on the machine.",
};

const RELEASES = "https://releases.iogrid.org/latest/";

/** The packages of a release; nothing that is not built. */
const DETAILS: Record<
  SystemId,
  { runsOn: string; packages: { label: string; file: string }[] }
> = {
  mac: {
    runsOn: "macOS 13 or later, Apple Silicon and Intel",
    // One file for both, and only with Apple's signature: see macDownloadUrl().
    packages: [],
  },
  win: {
    runsOn: "Windows 10 and 11, x64",
    packages: [{ label: "x64 (.msi)", file: "iogrid-windows-x64.msi" }],
  },
  linux: {
    runsOn: "amd64 and arm64, with systemd",
    packages: [
      { label: "amd64 (.deb)", file: "iogrid-linux-amd64.deb" },
      { label: "arm64 (.deb)", file: "iogrid-linux-arm64.deb" },
      { label: "x86_64 (.rpm)", file: "iogrid-linux-x86_64.rpm" },
      { label: "aarch64 (.rpm)", file: "iogrid-linux-aarch64.rpm" },
    ],
  },
};

export default function InstallPage() {
  const installation = { site: siteUrl(), api: apiUrl() };
  const macDownload = macDownloadUrl();
  const packages = (id: SystemId) => [
    ...(id === "mac" && macDownload ? [{ label: "Apple Silicon and Intel (.pkg)", href: macDownload }] : []),
    ...DETAILS[id].packages.map((p) => ({ label: p.label, href: RELEASES + p.file })),
  ];
  return (
    <MarketingShell>
      <PageHero
        eyebrow="Install"
        title="Install iogrid"
        subtitle="One command per machine. It downloads the program, checks it, connects it to your account and starts it."
      />

      <div className="mx-auto max-w-3xl space-y-12 px-4 py-12 sm:px-6">
        <section aria-labelledby="add">
          <h2 id="add" className="text-xl font-semibold tracking-tight">
            Add a machine
          </h2>
          <p className="mt-2 text-muted-foreground">
            {CLOSED}{" "}
            <Link href="/beta" className="underline">
              Ask for an invitation
            </Link>
          </p>
          <ol className="mt-4 list-decimal space-y-2 pl-6 text-foreground">
            <li>Sign in and choose the system. You get a command with a code in it, for one machine. Start it within 30 minutes.</li>
            <li>Run the command on the machine.</li>
            <li>The page shows the machine as soon as it is online.</li>
          </ol>
          <Link
            href="/onboard"
            className="mt-6 inline-flex items-center justify-center rounded-md bg-foreground px-4 py-2 text-sm font-medium text-background transition-colors hover:bg-foreground/90"
          >
            Sign in and get the command
          </Link>
        </section>

        <div className="space-y-6">
          <p className="text-muted-foreground">
            This is the command for each system. The page behind the button puts
            your code in place of YOUR-CODE.
          </p>
          {SYSTEMS.map((s) => (
            <section
              key={s.id}
              id={s.id}
              aria-labelledby={`install-${s.id}`}
              className="rounded-lg border border-border p-4 sm:p-6"
            >
              <h2
                id={`install-${s.id}`}
                className="text-xl font-semibold tracking-tight"
              >
                {s.label}
              </h2>
              <p className="mt-1 text-sm text-muted-foreground">
                {DETAILS[s.id].runsOn}. Paste the command into {s.shell}.{" "}
                {s.rights}
              </p>
              <Command text={installCommand(s.id, installation, "YOUR-CODE")} />
              {packages(s.id).length > 0 ? (
                <>
                  <h3 className="mt-4 text-sm font-semibold">Packages</h3>
                  <ul className="mt-2 flex flex-wrap gap-2">
                    {packages(s.id).map((p) => (
                      <li key={p.href}>
                        <a
                          href={p.href}
                          className="inline-block rounded-md border border-border px-3 py-2 text-sm hover:bg-muted"
                        >
                          {p.label}
                        </a>
                      </li>
                    ))}
                  </ul>
                </>
              ) : null}
            </section>
          ))}
          <p className="text-sm text-muted-foreground">
            {macDownload
              ? "The package for a Mac opens your browser at its end, and there you connect the Mac. "
              : ""}
            The packages for Windows and Linux install the program only; run the command on that
            machine afterwards to connect it to your account. Windows warns about its package,
            because it is not signed yet.
          </p>
        </div>

        <section aria-labelledby="update">
          <h2 id="update" className="text-xl font-semibold tracking-tight">
            Update a machine
          </h2>
          <p className="mt-2 text-muted-foreground">
            On a machine that is connected already, run the command without a
            code. It updates the program and restarts it; the connection to your
            account and the settings stay. On any other machine it installs
            nothing.
          </p>
          <p className="mt-2 text-muted-foreground">
            An update never switches on iPhone builds. A Mac takes part only
            after a yes of its owner: put IOGRID_IOS_RUNNER=tart in front of sh
            for yes, IOGRID_IOS_RUNNER=off for no.
          </p>
          {SYSTEMS.map((s) => (
            <div key={s.id} className="mt-4">
              <h3 className="text-sm font-semibold">{s.label}</h3>
              <Command text={installCommand(s.id, installation)} />
            </div>
          ))}
        </section>

        <p className="text-sm text-muted-foreground">
          Looking for the VPN?{" "}
          <Link href="/vpn" className="underline">
            It has its own program
          </Link>
          .
        </p>
      </div>
    </MarketingShell>
  );
}

function Command({ text }: { text: string }) {
  return (
    <pre className="mt-2 whitespace-pre-wrap break-all rounded-md bg-muted px-3 py-2 font-mono text-sm text-foreground">
      <code>{text}</code>
    </pre>
  );
}
