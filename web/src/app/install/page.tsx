import { redirect } from "next/navigation";

import { CLOSED } from "@/content/products";
import { ButtonLink, CodeLine, Details, Head, Section } from "@/design";
import { whoIsHere } from "@/lib/has-session";
import { apiUrl, containerFolderUrl, macDownloadUrl, macVpnDownloadUrl, siteUrl, windowsVpnDownloadUrl } from "@/lib/hosts";
import { containerCommands, installCommand, type Installation, SYSTEMS, type SystemId } from "@/lib/pairing";
import { LINUX_PAGE, MAC_STEPS, WINDOWS_PAGE } from "@/lib/vpn";
import { Outside } from "@/outside/frame";

/**
 * /install: what the line for a Mac or PC does, for people who are not signed in.
 * The line itself, with its code, comes from /macs/new/get, and whoever is signed in is
 * led there. `?files`: he came from there for the program as a file.
 */
export const metadata = {
  title: { absolute: "Install ioGrid — Mac, Windows and Linux" },
  description: "Connect a Mac or PC to ioGrid with one line: sign in, copy the line, paste it on that Mac or PC.",
};

const RELEASES = "https://releases.iogrid.org/latest/";
const CONTAINER_GUIDE = "https://github.com/iogrid/iogrid/blob/main/installer/README.md#as-a-container";

/** What it runs on, and the files of a release; nothing that is not built. */
const DETAILS: Record<SystemId, { runsOn: string; files: { label: string; file: string }[] }> = {
  mac: {
    runsOn: "macOS 13 or later, with an Apple or an Intel chip.",
    // One file for both, and only with Apple's signature: see macDownloadUrl().
    files: [],
  },
  win: {
    runsOn: "Windows 10 and 11, x64.",
    files: [{ label: "x64 (.msi)", file: "iogrid-windows-x64.msi" }],
  },
  linux: {
    runsOn: "amd64 and arm64: Ubuntu, Debian, Fedora, Red Hat and its family, Amazon Linux, Arch, and Alpine.",
    files: [
      { label: "amd64 (.deb)", file: "iogrid-linux-amd64.deb" },
      { label: "arm64 (.deb)", file: "iogrid-linux-arm64.deb" },
      { label: "x86_64 (.rpm)", file: "iogrid-linux-x86_64.rpm" },
      { label: "aarch64 (.rpm)", file: "iogrid-linux-aarch64.rpm" },
    ],
  },
};

/** What is left to do after a file was opened. */
const AFTER_THE_FILE: Record<SystemId, string> = {
  mac: "It opens your browser at its end, and there you connect the Mac.",
  win: "It installs the program only: start the line afterwards to connect it. Windows warns about this file, because it is not signed yet.",
  linux: "It installs the program only: start the line afterwards to connect it.",
};

const STEPS = [
  { title: "Sign in and choose the system", more: "You get a line with a code in it, for one Mac or PC. Start it within 30 minutes." },
  { title: "Paste the line on that Mac or PC", more: "It downloads the program, checks it, connects it to your account and starts it." },
  { title: "It appears on the page", more: "As soon as it is there. You need not look for it." },
];

export default async function InstallPage({ searchParams }: { searchParams: Promise<{ files?: string }> }) {
  if ((await searchParams).files === undefined && (await whoIsHere())) redirect("/macs/new/get");
  const installation = { site: siteUrl(), api: apiUrl() };
  const macDownload = macDownloadUrl();
  const containers = containerFolderUrl();
  // In a container a Linux computer shares the internet of a home.
  const noWorkYet = (id: SystemId) => id === "win" || (id === "linux" && !containers);
  /** Where the small package with the VPN alone is, or "". */
  const vpnAlone: Record<SystemId, string> = {
    mac: macVpnDownloadUrl() && `/vpn#${MAC_STEPS}`,
    win: windowsVpnDownloadUrl() && WINDOWS_PAGE,
    linux: LINUX_PAGE,
  };
  const files = (id: SystemId) => [
    ...(id === "mac" && macDownload ? [{ label: "for every Mac (.pkg)", href: macDownload }] : []),
    ...DETAILS[id].files.map((p) => ({ label: p.label, href: RELEASES + p.file })),
  ];
  return (
    <Outside>
      <Head title="Install ioGrid" lead={`One line per Mac or PC. ${CLOSED}`}>
        <ol className="ol mt-7">
          {STEPS.map(({ title, more }) => (
            <li key={title}>
              <b>{title}</b>
              <p className="soft mt-1">{more}</p>
            </li>
          ))}
        </ol>
        <div className="row mt-7">
          <ButtonLink href="/macs/new/get">Sign in and get the line</ButtonLink>
          <ButtonLink look="line" href="/ask?for=mac">
            Ask for an invitation
          </ButtonLink>
        </div>
      </Head>

      {SYSTEMS.map((s) => (
        <Section key={s.id} id={s.id} title={s.label}>
          <p className="soft mt-3">
            {DETAILS[s.id].runsOn} {noWorkYet(s.id) ? "It can be connected, but there is no work for it yet. " : ""}Paste the line into {s.shell}. {s.rights}
          </p>
          <div className="mt-4">
            <CodeLine>{installCommand(s.id, installation, "YOUR-CODE")}</CodeLine>
          </div>
          {files(s.id).length > 0 ? (
            <>
              <h3 className="h3 mt-5">Or the program as a file</h3>
              <p className="soft mt-1">{AFTER_THE_FILE[s.id]}</p>
              <ul className="row mt-3">
                {files(s.id).map((p) => (
                  <li key={p.href}>
                    <ButtonLink plain small look="line" href={p.href}>
                      <span className="vh">{s.label} </span>
                      {p.label}
                    </ButtonLink>
                  </li>
                ))}
              </ul>
            </>
          ) : null}
          {vpnAlone[s.id] ? (
            <p className="soft mt-5">
              You only want the VPN, and share nothing?{" "}
              <ButtonLink look="word" href={vpnAlone[s.id]} about={`for ${s.label}`}>
                There is a small package for that
              </ButtonLink>
            </p>
          ) : null}
          {s.id === "linux" && containers ? <InAContainer folder={containers} installation={installation} /> : null}
        </Section>
      ))}

      <Section id="update" title="Update a Mac or PC">
        <p className="soft mt-3">
          On one that is connected already, start the line without a code. It updates the program and starts it again; the connection to your account and the
          settings stay. On any other it installs nothing.
        </p>
        <p className="soft mt-3">
          An update never switches on iPhone builds. A Mac takes part only after a yes of its owner: put <code className="break-words">IOGRID_IOS_RUNNER=tart</code> in front of sh for
          yes, <code className="break-words">IOGRID_IOS_RUNNER=off</code> for no.
        </p>
        {SYSTEMS.map((s) => (
          <div key={s.id} className="mt-5">
            <h3 className="h3 mb-2">{s.label}</h3>
            <CodeLine>{installCommand(s.id, installation)}</CodeLine>
          </div>
        ))}
        <p className="soft mt-7">
          Came for the VPN?{" "}
          <ButtonLink look="word" href="/vpn#devices">
            See it for your device
          </ButtonLink>
        </p>
      </Section>
    </Outside>
  );
}

/** The same program in Docker or Podman. What it shares, and what it needs of the computer, stands in the command. */
function InAContainer({ folder, installation }: { folder: string; installation: Installation }) {
  const { load, start, connect } = containerCommands(folder, installation);
  return (
    <div className="mt-5">
      <Details title="Or in Docker or Podman">
        <p>
          It shares the internet of your home, and nothing else yet. Without <code className="break-words">IOGRID_SHARE_CONNECTION=yes</code> in the command it
          shares nothing. New versions come by themselves. With Podman, write podman for docker.
        </p>
        <ol className="ol mt-4">
          <li>
            <b>Load it</b>
            <CodeLine>{load}</CodeLine>
          </li>
          <li>
            <b>Start it</b>
            <CodeLine>{start}</CodeLine>
            <p className="soft mt-1">Your router has to forward port 51820 (UDP) to this computer, so that phones reach it.</p>
          </li>
          <li>
            <b>Connect it to your account</b>
            <CodeLine>{connect}</CodeLine>
            <p className="soft mt-1">
              It asks for a code. Sign in and get the line for Linux: the code stands there behind <code className="break-words">IOGRID_PAIR_CODE=</code>.
            </p>
          </li>
        </ol>
        <p className="mt-4">
          <ButtonLink look="word" href={CONTAINER_GUIDE}>
            More, and how to take it away again
          </ButtonLink>
        </p>
      </Details>
    </div>
  );
}
