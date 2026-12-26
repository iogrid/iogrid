import { Shell } from "@/components/layout/shell";
import { Head } from "@/design";
import { AbusePanel } from "./panel";

export const metadata = { title: "Abuse rules" };

/**
 * /abuse — the filter rules of antiabuse-svc, so on-call can verify what is
 * being blocked now.
 *
 * Moved out of web/src/app/admin/abuse/ in EPIC #422 Phase 1.
 */
export default function AdminAbusePage() {
  return (
    <Shell>
      <Head
        title="Abuse rules"
        lead="What antiabuse-svc blocks now. There is no queue of flagged events yet."
      />
      <div className="sec end">
        <AbusePanel />
      </div>
    </Shell>
  );
}
