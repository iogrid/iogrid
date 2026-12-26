import Link from "next/link";
import { headers } from "next/headers";

import { ThemeToggle } from "@/components/theme-toggle";
import { apiUrl, macDownloadUrl, programHasSwitches, siteUrl } from "@/lib/hosts";
import { detectSystem } from "@/lib/pairing";
import { signedIn } from "@/lib/signed-in";
import { AddMachine } from "./add-machine";

export const metadata = {
  title: { absolute: "Add a machine — iogrid" },
};

/**
 * /onboard — the only way to add a machine (#859). The middleware sends people
 * without a session to sign in and back here.
 */
export default async function OnboardPage() {
  const { email } = await signedIn("/onboard");
  const system = detectSystem((await headers()).get("user-agent") ?? "");

  return (
    <main className="mx-auto max-w-2xl px-4 py-12 sm:px-6 sm:py-16">
      <div className="flex items-center justify-between">
        <Link
          href="/provider"
          className="text-sm text-muted-foreground hover:underline"
        >
          ← Your machines
        </Link>
        <ThemeToggle />
      </div>
      <h1 className="mt-6 text-3xl font-bold">Add a machine</h1>
      <p className="mt-2 text-sm text-muted-foreground">
        Install the iogrid program on a Mac, Linux or Windows machine and connect it to{" "}
        {email ? (
          <span className="break-words font-medium text-foreground">
            {email}
          </span>
        ) : (
          "your account"
        )}
        .
      </p>
      <AddMachine
        initialSystem={system ?? "mac"}
        installation={{ site: siteUrl(), api: apiUrl() }}
        macDownload={macDownloadUrl()}
        switches={programHasSwitches()}
      />
    </main>
  );
}
