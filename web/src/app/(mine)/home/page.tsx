import type { Metadata } from "next";

import { Home } from "@/components/home/home";
import { signedIn } from "@/lib/signed-in";
import { tellMe } from "@/outside/actions";

export const metadata: Metadata = { title: "Home" };

/** /home: what comes in, the one balance, what goes out. */
export default async function HomePage() {
  await signedIn("/home");
  return <Home tellMe={tellMe} />;
}
