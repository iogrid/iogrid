import type { Metadata } from "next";

import { Frame } from "@/components/layout/frame";
import { BackToPhone } from "@/components/phones/back-to-phone";
import { auth } from "@/lib/auth";

export const metadata: Metadata = { title: { template: "%s, ioGrid", default: "ioGrid" }, robots: { index: false } };

/**
 * Every page of somebody who is signed in. Each page itself sends whoever is not to the sign-in, with the
 * way back to that page: only it knows its own address.
 */
export default async function MineLayout({ children }: { children: React.ReactNode }) {
  const user = (await auth())?.user;
  if (!user) return children;
  return (
    <Frame me={user.name || user.email || "You"}>
      <BackToPhone />
      {children}
    </Frame>
  );
}
