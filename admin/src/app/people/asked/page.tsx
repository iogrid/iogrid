import { AskedPanel } from "@/components/asked/asked";
import { Shell } from "@/components/layout/shell";
import { Head } from "@/design";

export const metadata = { title: "Who asked" };

/** Who wants an invitation, or to hear when something opens, and the button that invites. */
export default function AskedPage() {
  return (
    <Shell here="people">
      <Head
        title="Who asked"
        lead="People who left their address at the website. Inviting one lets the address sign in and mails nothing: write to them."
        back={{ href: "/people", word: "People" }}
      />
      <div className="sec end">
        <AskedPanel />
      </div>
    </Shell>
  );
}
