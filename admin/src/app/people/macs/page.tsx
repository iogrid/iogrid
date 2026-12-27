import { Shell } from "@/components/layout/shell";
import { Macs } from "@/components/macs/list";
import { Head } from "@/design";

export const metadata = { title: "Macs" };

/** Every machine that was added, with who waits for a yes on top. */
export default function MacsPage() {
  return (
    <Shell here="people">
      <Head title="Macs" lead="Every machine that was ever added, what it is, and whether it may work." back={{ href: "/people", word: "People" }} />
      <div className="sec end">
        <Macs />
      </div>
    </Shell>
  );
}
