"use client";

import { useWorkspace } from "@/lib/use-workspace";

/** How the VPN's program is signed in: with a key of this page, and the number of the workspace that it belongs to. */
export function VpnLogin() {
  const { id } = useWorkspace();
  if (!id) return null;
  return (
    <section className="mt-12 max-w-2xl text-sm" aria-labelledby="vpn-login">
      <h2 id="vpn-login" className="text-base font-semibold">
        For whoever tests the VPN
      </h2>
      <p className="mt-1 text-muted-foreground">
        The VPN is not open yet. Its program for Linux is signed in with a key from here, in place of KEY:
      </p>
      <code className="mt-3 block break-all rounded-md bg-muted px-3 py-2">{`iogrid login --api-key=KEY --customer-id=${id}`}</code>
    </section>
  );
}
