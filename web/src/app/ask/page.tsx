import type { Metadata } from "next";

import { doorPage, type DoorQuery } from "@/app/in/door-page";

export const metadata: Metadata = {
  title: "Ask for an invitation",
  description: "Today ioGrid is open for invited people. Leave your address, and we write to you.",
};

/** /ask: for whoever has no invitation, or not yet the app. `?for=phone`, `mac` or `vpn` is what brings him. */
export default async function AskPage({ searchParams }: { searchParams: Promise<DoorQuery> }) {
  return doorPage("ask", await searchParams);
}
