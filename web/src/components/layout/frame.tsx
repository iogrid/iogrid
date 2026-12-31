"use client";

import * as React from "react";
import { usePathname } from "next/navigation";

import { Bar, Foot, Head, PLACES, Said, Skip, TopLine } from "@/design";
import { WorkspaceChoice } from "@/components/dashboard/workspace-choice";
import { macSide, phoneSide } from "@/lib/home/words";
import { clock } from "@/lib/phones";
import { useWorkspace, useWorkspaceLink } from "@/lib/use-workspace";
import { sumOf, useWallet, WalletProvider } from "@/lib/wallet";

/** The name or address of whoever is signed in, and the way to tell the bar that the balance itself is in sight. */
const Mine = React.createContext<{ me: string; admin?: string; setAway: (away: boolean) => void }>({ me: "", setAway: () => {} });

export const useMe = () => React.useContext(Mine).me;
/** Where the administrator view is, for whoever runs ioGrid. */
export const useAdmin = () => React.useContext(Mine).admin;

/** The bar goes away while `ref`, the balance itself, can be seen: never the same number twice. */
export function useInSight(ref: React.RefObject<Element | null>) {
  const { setAway } = React.useContext(Mine);
  React.useEffect(() => {
    if (!ref.current || typeof IntersectionObserver === "undefined") return setAway(false);
    const eye = new IntersectionObserver(([seen]) => setAway(!!seen?.isIntersecting), { rootMargin: "-70px 0px 0px 0px" });
    eye.observe(ref.current);
    return () => {
      eye.disconnect();
      setAway(false);
    };
  }, [ref, setAway]);
}

/**
 * What stands around every page of somebody who is signed in: the way home, and the bar that says what his
 * Macs do, what he has and what his phones do. There are no sides to choose: one home, one balance.
 */
export function Frame({ me, admin, children }: { me: string; admin?: string; children: React.ReactNode }) {
  // Home begins with the balance in sight: the bar does not come first and go then.
  const [away, setAway] = React.useState(true);
  const mine = React.useMemo(() => ({ me, admin, setAway }), [me, admin]);
  const home = usePathname() === PLACES.home;
  const link = useWorkspaceLink();
  return (
    <WalletProvider>
      <Mine.Provider value={mine}>
        <Said>
          <div className="io">
            <Skip />
            {/* Home stands on two colours, so it has a line of its own. */}
            {home ? null : <TopLine me={me} admin={admin} home={link(PLACES.home)} />}
          </div>
          {children}
          <MyBar away={home && away} />
        </Said>
      </Mine.Provider>
    </WalletProvider>
  );
}

const HERE = { [PLACES.macs]: "macs", [PLACES.phones]: "phones", "/show": "phones", "/builds": "phones", [PLACES.programs]: "phones", [PLACES.balance]: "balance" } as const;

function MyBar({ away }: { away: boolean }) {
  const path = usePathname();
  const read = useWallet();
  const { id, all } = useWorkspace();
  const link = useWorkspaceLink();
  const { all: sum } = sumOf(read);
  const here = Object.entries(HERE).find(([place]) => path === place || path.startsWith(`${place}/`))?.[1];
  const whose = all.length > 1 ? all.find((w) => w.id === id)?.name : undefined;
  return (
    <div className="io">
      <Bar
        here={here}
        away={away}
        macs={macSide(read)}
        phones={phoneSide(read)}
        balance={sum}
        under={read.loading ? "one moment" : sum === null ? "no answer" : read.failed && read.at ? `at ${clock(read.at)}` : (whose ?? "GRID")}
        links={{ macs: PLACES.macs, balance: link(PLACES.balance), phones: link(PLACES.phones) }}
      />
    </div>
  );
}

/** A page of today below the new frame: its heading, then its content as it was. */
export function Page({
  title,
  lead,
  back,
  actions,
  choice,
  children,
}: {
  title: string;
  lead?: string;
  back?: { href: string; word: string };
  actions?: React.ReactNode;
  /** It shows one workspace: whoever has more than one chooses here. */
  choice?: boolean;
  children: React.ReactNode;
}) {
  return (
    <main id="page" tabIndex={-1} className="outline-none">
      <div className="io">
        <Head title={title} lead={lead} back={back}>
          {actions}
        </Head>
      </div>
      <div className="mx-auto max-w-[80rem] px-5 pb-16 md:px-14">{choice ? <WorkspaceChoice>{children}</WorkspaceChoice> : children}</div>
      <div className="io pb-28 md:pb-0">
        <Foot />
      </div>
    </main>
  );
}
