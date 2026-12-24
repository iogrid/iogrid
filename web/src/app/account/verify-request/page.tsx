import Link from "next/link";

export const metadata = { title: "Check your mail" };

/**
 * After somebody has asked for a sign-in link: the same for every address. A mail
 * may not leave, and nobody may see here for which address that is, so the page
 * promises none. web/ and admin/ have the same copy.
 */
export default function VerifyRequestPage() {
  return (
    <main className="mx-auto max-w-md px-6 py-16">
      <h1 className="text-3xl font-bold">Check your mail</h1>
      <p className="mt-4">
        If this address can get a sign-in link now, it is on its way.
      </p>
      <p className="mt-4 text-sm text-muted-foreground">
        No mail after a few minutes? Look in your spam folder and check the
        address. We send only a few links an hour: the last one that you got
        still works, or try again in an hour.
      </p>
      <p className="mt-6">
        <Link href="/account" className="text-sm font-medium underline">
          Back to sign in
        </Link>
      </p>
    </main>
  );
}
