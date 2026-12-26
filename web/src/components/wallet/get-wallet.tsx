"use client";

import * as React from "react";
import { WalletReadyState } from "@solana/wallet-adapter-base";
import { useWallet } from "@solana/wallet-adapter-react";
import { Button } from "@/components/ui/button";

const PHANTOM = "https://phantom.com";
/** Set while somebody is away to install a wallet. */
const AWAY = "iogrid.gets-a-wallet";

/**
 * For who has no wallet in this browser: what a wallet is and how to get one. It shows
 * nothing when there is one.
 *
 * On a computer a wallet is an extension. A page that was open before the extension was
 * installed does not see it, so this one is loaded again when he comes back. On a phone it
 * is an app, and only pages in the app's own browser see it.
 */
export function GetWallet({ children }: { children?: React.ReactNode }) {
  const { wallets, connected } = useWallet();
  const has = connected || wallets.some((w) => w.readyState === WalletReadyState.Installed);
  const [phone, setPhone] = React.useState<boolean | null>(null); // not known on the server

  React.useEffect(() => setPhone(isPhone()), []);
  React.useEffect(() => {
    if (has) remember(false);
    const back = () => {
      if (!document.hidden && !has && isAway()) window.location.reload();
    };
    document.addEventListener("visibilitychange", back);
    return () => document.removeEventListener("visibilitychange", back);
  }, [has]);

  if (has || phone === null) return null;
  const here = window.location;
  return (
    <div className="mt-3 space-y-2 rounded-md border border-border-strong bg-muted p-3 text-sm">
      <p>
        <span className="font-medium">A wallet is a free app that holds your GRID.</span>{" "}
        {phone
          ? "Phantom is one. Get it, then open this page in it: a wallet on a phone works only with pages in its own browser. You sign in there once more. You can also do this on a computer."
          : "Phantom is one, an extension for Chrome, Edge and Brave. Get it, create your wallet in it, then come back to this page."}
      </p>
      <div className="flex flex-wrap gap-2">
        <Button asChild>
          <a
            href={`${PHANTOM}/download`}
            target="_blank"
            rel="noreferrer"
            onClick={() => remember(!phone)}
          >
            Get Phantom
          </a>
        </Button>
        {phone ? (
          <Button asChild variant="outline">
            <a
              href={`${PHANTOM}/ul/browse/${encodeURIComponent(here.href)}?ref=${encodeURIComponent(here.origin)}`}
            >
              Open this page in Phantom
            </a>
          </Button>
        ) : null}
      </div>
      {children && !phone ? <p className="text-muted-foreground">{children}</p> : null}
    </div>
  );
}

export function isPhone(): boolean {
  // An iPad calls itself a Mac.
  const agent = navigator.userAgent;
  return /android|iphone|ipad|ipod/i.test(agent) || (/mac/i.test(agent) && navigator.maxTouchPoints > 1);
}

// A browser can refuse to store anything. Then he loads the page again himself.
function remember(away: boolean) {
  try {
    if (away) sessionStorage.setItem(AWAY, "1");
    else sessionStorage.removeItem(AWAY);
  } catch {}
}

function isAway(): boolean {
  try {
    return sessionStorage.getItem(AWAY) !== null;
  } catch {
    return false;
  }
}
