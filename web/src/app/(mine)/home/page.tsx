import type { Metadata } from "next";

import { Home } from "@/components/home/home";
import { apiUrl } from "@/lib/hosts";
import { signedIn } from "@/lib/signed-in";
import { tellMe } from "@/outside/actions";

export const metadata: Metadata = { title: "Home" };

/** /home: the one balance, what comes in, what goes out, and the five services. */
export default async function HomePage() {
  await signedIn("/home");
  return <Home tellMe={tellMe} api={apiUrl()} />;
}
