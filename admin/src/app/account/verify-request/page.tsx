import type { Route } from "next";
import Link from "next/link";

import { Door } from "../door";

export const metadata = { title: "Check your mail" };

/**
 * After somebody has asked for a sign-in link: the same for every address. A mail
 * may not leave, and nobody may see here for which address that is, so the page
 * promises none. The website says the same at /in.
 */
export default function VerifyRequestPage() {
  return (
    <Door title="Check your mail">
      <p>If this address can get a sign-in link now, it is on its way.</p>
      <p className="soft" style={{ marginTop: 14 }}>
        No mail after a few minutes? Look in your spam folder and check the address. We send only a few links an hour: the last one
        that you got still works, or try again in an hour.
      </p>
      <Link className="txt" href={"/account" as Route} style={{ marginTop: 18 }}>
        Back to sign in
      </Link>
    </Door>
  );
}
