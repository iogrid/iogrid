import type { Metadata } from "next";

import { ApiKeysPanel } from "@/app/customer/api-keys/panel";
import { VpnLogin } from "@/app/customer/api-keys/vpn-login";
import { Page } from "@/components/layout/frame";
import { ButtonLink } from "@/design";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "Builds" };

/** /builds: for tools that build apps here. Today that is their keys. */
export default async function BuildsPage() {
  await signedIn("/builds");
  return (
    <Page
      title="Keys for your tools"
      lead="With a key a program builds apps for you and pays from this balance."
      choice
      actions={
        <div className="row" style={{ marginTop: 20 }}>
          <ButtonLink look="word" href="/builds/addresses">
            Open an address through a home
          </ButtonLink>
        </div>
      }
    >
      <ApiKeysPanel />
      <VpnLogin />
    </Page>
  );
}
