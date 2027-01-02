import * as React from "react";

import { Row, Rows } from "@/design";
import { LINUX_STEPS } from "@/lib/vpn";
import { CopyBlock } from "./copy-block";

const OURS = "https://releases.iogrid.org/latest";

/**
 * What a whole Linux computer needs for the VPN, once: our signed repository, and the package from it, as
 * installer/README.md has them and installer/test/linux-repo.sh tries them on new systems. Each block is one command: so a
 * question for a password does not take the next line for an answer. Ubuntu and Debian come without curl.
 */
const FAMILIES = [
  {
    name: "Debian and Ubuntu",
    from: "Debian 12, Ubuntu 22.04, or newer.",
    block: `sudo apt update && sudo apt install -y curl &&
sudo curl -fsSLo /etc/apt/sources.list.d/iogrid.sources ${OURS}/iogrid.sources &&
sudo apt update && sudo apt install iogrid-vpn`,
    asks: "",
    gone: "sudo apt remove iogrid-vpn",
  },
  {
    name: "Fedora and Red Hat",
    from: "Fedora 35, Red Hat 9 and its family, or newer.",
    block: `sudo curl -fsSLo /etc/yum.repos.d/iogrid.repo ${OURS}/iogrid.repo &&
sudo dnf install iogrid-vpn`,
    asks: "5506 0335 4B25 5EAF F2C5 C3E6 A87C C39B F5A4 8365",
    gone: "sudo dnf remove iogrid-vpn",
  },
] as const;

/** One line in the terminal, in a sentence. */
const Type = ({ children }: { children: string }) => <code style={{ color: "var(--ink)", overflowWrap: "anywhere" }}>{children}</code>;

const TakeAway = () => (
  <Row
    title="You can take it away again"
    more={<><Type>iogrid-vpn sign-out</Type>, then <Type>{FAMILIES[0].gone}</Type> or <Type>{FAMILIES[1].gone}</Type></>}
  />
);

/** What it is today: a command (vpn/README.md, "On Linux"). */
const ByCommand = () => (
  <div className="two mt-7">
    <div>
      <h3 className="h2">Then sign in.</h3>
      <p className="lead mt-3 mb-3">Your email, then the six digits from the mail.</p>
      <CopyBlock text="iogrid-vpn sign-in" about="the line that signs you in" />
      <h3 className="h2 mt-7">Switch it on.</h3>
      <p className="lead mt-3 mb-3">Everything on this computer then goes out at a place near you.</p>
      <CopyBlock text="iogrid-vpn on" about="the line that switches it on" />
      <p className="soft mt-3">It is a command today. The switch on the desktop comes next.</p>
    </div>
    <Rows>
      <Row title="Go somewhere else" more={<><Type>iogrid-vpn places</Type> shows where. <Type>iogrid-vpn on gb-london</Type> takes you to London.</>} />
      <Row title="Switch it off" more={<><Type>iogrid-vpn off</Type> does it, and so does a restart.</>} />
      <Row title="On a computer far away" more="Over ssh, type sudo in front. The connection ends when the VPN goes on. Restart the computer, and it is back." />
      <TakeAway />
    </Rows>
  </div>
);

/** With the panel and the sign beside the clock (vpn/README.md, "On a Linux desktop"). The command stays. */
const OnTheDesktop = () => (
  <div className="two mid mt-7">
    <div>
      <h3 className="h2">Then sign in.</h3>
      <p className="lead mt-3">
        Open “ioGrid VPN” from your programs. Your email, then the six digits from the mail. Then press the switch, and everything
        on this computer goes out at a place near you.
      </p>
      <Rows>
        <Row title="Go somewhere else" more="Click the place below the switch, or a light on the globe." />
        <Row
          title="Without the window"
          more="After a restart the sign of ioGrid is beside the clock, and its menu switches the VPN too. GNOME shows it only with the extension AppIndicator, which Ubuntu has."
        />
        <Row
          title="In a terminal"
          more={
            <>
              <Type>iogrid-vpn sign-in</Type>, <Type>iogrid-vpn on</Type> and <Type>iogrid-vpn off</Type> do the same, and{" "}
              <Type>iogrid-vpn places</Type> shows where.
            </>
          }
        />
        <Row
          title="On a computer far away"
          more="Use the terminal. Over ssh, type sudo in front. It asks first, because the connection ends when the VPN goes on. Restart the computer, and it is back."
        />
        <TakeAway />
      </Rows>
    </div>
    <div className="shots">
      <span className="shot desk">
        {/* eslint-disable-next-line @next/next/no-img-element -- one small file of our own, already in the size that it is shown in */}
        <img src="/desktop-on.webp" width={560} height={1085} alt="ioGrid VPN on a desktop, switched on: You are in Tokyo" loading="lazy" />
      </span>
    </div>
  </div>
);

/** How the VPN comes onto a Linux computer, and how it is used there. `sign`: the package has more than the command. */
export const LinuxSteps = ({ sign }: { sign?: boolean }) => (
  <section className="sec" id={LINUX_STEPS}>
    <h2 className="h1">On your Linux computer.</h2>
    <p className="lead mt-3">
      Copy one block into a terminal. It adds our signed repository, so new versions come with the updates of your system.
    </p>
    <div className="two mt-7">
      {FAMILIES.map(({ name, from, block, asks }) => (
        <div key={name}>
          <h3 className="h2">{name}</h3>
          <p className="soft small mt-1 mb-3">{from}</p>
          <CopyBlock text={block} about={`the lines for ${name}`} />
          {asks ? (
            <p className="soft small mt-3">
              dnf asks whether it may take our key. The right one is <Type>{asks}</Type>
            </p>
          ) : null}
        </div>
      ))}
    </div>
    {sign ? <OnTheDesktop /> : <ByCommand />}
  </section>
);
