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

/** How the VPN comes onto a Linux computer, and how it is used there: a command today (vpn/README.md, "On Linux"). */
export const LinuxSteps = () => (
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
    <div className="two mt-7">
      <div>
        <h3 className="h2">Then switch it on.</h3>
        <p className="lead mt-3 mb-3">Everything on this computer then goes out at a place near you.</p>
        <CopyBlock text="iogrid-vpn on" about="the line that switches it on" />
        <p className="soft mt-3">It is a command today. The switch on the desktop comes next.</p>
      </div>
      <Rows>
        <Row title="Go somewhere else" more={<><Type>iogrid-vpn places</Type> shows where. <Type>iogrid-vpn on gb-london</Type> takes you to London.</>} />
        <Row title="Switch it off" more={<><Type>iogrid-vpn off</Type> does it, and so does a restart.</>} />
        <Row title="Use your month here" more={<>Type <Type>iogrid-vpn month</Type>, then paste the code of your month.</>} />
        <Row title="On a computer far away" more="Over ssh, type sudo in front. The connection ends when the VPN goes on. Restart the computer, and it is back." />
        <Row title="You can take it away again" more={<><Type>{FAMILIES[0].gone}</Type>, or <Type>{FAMILIES[1].gone}</Type></>} />
      </Rows>
    </div>
  </section>
);
