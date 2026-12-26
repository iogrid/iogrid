import type { Metadata } from "next";

import { ButtonLink, Head, PLACES, TopLine } from "@/design";
import { auth } from "@/lib/auth";

export const metadata: Metadata = { title: "This page is not here", robots: { index: false } };

/** For every address that leads nowhere, with status 404. */
export default async function NotFound() {
  const user = (await auth().catch(() => null))?.user;
  return (
    <div className="io">
      <TopLine me={user ? user.name || user.email || "You" : null} />
      <main id="page">
        <Head title="This page is not here." lead="Perhaps the address has a mistake, or the page has moved.">
          <div className="row" style={{ marginTop: 24 }}>
            <ButtonLink href={user ? PLACES.home : "/"}>{user ? "To Home" : "To the first page"}</ButtonLink>
          </div>
        </Head>
      </main>
    </div>
  );
}
