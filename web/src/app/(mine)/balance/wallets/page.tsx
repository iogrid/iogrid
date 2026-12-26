import type { Metadata } from "next";

import { WalletsView } from "@/app/account/wallets/view";
import { Page } from "@/components/layout/frame";
import { signedIn } from "@/lib/signed-in";

export const metadata: Metadata = { title: "My wallets" };

export default async function WalletsPage() {
  await signedIn("/balance/wallets");
  return (
    <Page title="My wallets" lead="Solana wallets that belong to your account." back={{ href: "/balance", word: "My balance" }}>
      <WalletsView />
    </Page>
  );
}
