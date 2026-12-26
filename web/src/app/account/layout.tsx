import type { Metadata } from "next";

import { Frame } from "@/components/layout/frame";
import { auth } from "@/lib/auth";

export const metadata: Metadata = { title: { template: "%s, ioGrid", default: "ioGrid" } };

/** The sign-in stands alone. Whoever is signed in, and makes a key for his next sign-in, has the frame of every page. */
export default async function AccountLayout({ children }: { children: React.ReactNode }) {
  const user = (await auth())?.user;
  if (!user) return children;
  return <Frame me={user.name || user.email || "You"}>{children}</Frame>;
}
