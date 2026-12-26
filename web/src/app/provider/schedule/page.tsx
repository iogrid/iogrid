import { PortalShell } from "@/components/layout/portal-shell";
import { PROVIDER_NAV } from "@/app/provider/nav";
import { BEFORE } from "@/content/before-switches";
import { CONNECTION_OF_A_MAC } from "@/content/products";
import { programHasSwitches } from "@/lib/hosts";
import { ScheduleEditor } from "./editor";

export const metadata = {
  title: "Schedule — iogrid",
};

/**
 * /provider/schedule — caps sliders + calendar + categories + blocklist
 * in one form. The page is a server component that just renders the
 * client island; the island GETs its own initial state so navigating
 * here doesn't block on the request.
 */
export default function ProvideSchedulePage() {
  return (
    <PortalShell
      badge="Provider"
      title="Schedule"
      subtitle={`Resource caps, calendar windows, accepted categories and blocked destinations. ${
        programHasSwitches()
          ? `They are saved here, but your machines do not receive them yet. ${CONNECTION_OF_A_MAC}`
          : BEFORE.schedule
      }`}
      nav={PROVIDER_NAV}
      activeHref="/provider/schedule"
    >
      <ScheduleEditor />
    </PortalShell>
  );
}
