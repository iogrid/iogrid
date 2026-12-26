import type { Metadata } from "next";

import { doorPage, type DoorQuery } from "./door-page";

export const metadata: Metadata = { title: "Sign in", robots: { index: false, follow: true } };

/** /in: a code by mail, or another way to sign in, and then to the page that was wanted (`?to=`). */
export default async function InPage({ searchParams }: { searchParams: Promise<DoorQuery> }) {
  return doorPage("in", await searchParams);
}
