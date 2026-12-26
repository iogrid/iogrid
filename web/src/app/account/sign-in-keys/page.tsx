import { notFound } from "next/navigation";

import { PortalShell } from "@/components/layout/portal-shell";

import { storeApple, storeGoogle } from "./actions";
import { KeyForms, SignInAgain, type StoredAt } from "./forms";
import { keysPage } from "./open";

/**
 * Where one person types in what Google and Apple gave him for "Continue with ...". For everybody
 * else, and after that, there is no such page (`open.ts`, docs/RUNBOOKS.md §5).
 */
export default async function SignInKeysPage() {
  const page = await keysPage();
  if (!page) notFound();
  const { google, apple } = page.stored;
  const when = (at?: Date, keyId?: string): StoredAt => ({ at: at?.toISOString(), keyId });
  return (
    <PortalShell
      title="Connect Google and Apple"
      subtitle="What you type in here is stored and never shown again. When both are stored, this page is gone."
    >
      {page.justNow ? (
        <KeyForms
          google={{ store: storeGoogle, stored: google && when(google.at) }}
          apple={{ store: storeApple, stored: apple && when(apple.at, apple.keyId) }}
        />
      ) : (
        <div className="max-w-md space-y-3 text-sm">
          <p>Please sign in again first, with the mail that we send you. This page takes what you type in for five minutes after that, so have everything ready.</p>
          <SignInAgain />
        </div>
      )}
    </PortalShell>
  );
}
