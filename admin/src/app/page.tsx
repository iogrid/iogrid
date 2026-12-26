import { Alarms } from "@/app/alarms";
import { Shell } from "@/components/layout/shell";
import { Head } from "@/design";

export const metadata = { title: { absolute: "Today, ioGrid inside" } };

/**
 * Today: what needs a person now. Who may open it is decided before it, for every page of this app
 * (src/middleware.ts), and once more behind it, for every call (src/lib/bff-proxy.ts and gateway-bff).
 */
export default function TodayPage() {
  return (
    <Shell here="today">
      <Head title="Today" lead="What needs somebody now." />
      <div className="sec end">
        <Alarms />
      </div>
    </Shell>
  );
}
