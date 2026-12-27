import { Shell } from "@/components/layout/shell";
import { Head } from "@/design";
import { Versions } from "./versions";

export const metadata = { title: "Versions" };

/** /versions — which version of the program each machine has, and which one it should have. */
export default function AdminVersionsPage() {
  return (
    <Shell>
      <Head
        title="Versions"
        lead="Which version of the program each machine has, and which one it should have."
        back={{ href: "/", word: "Today" }}
      />
      <div className="sec end">
        <Versions />
      </div>
    </Shell>
  );
}
