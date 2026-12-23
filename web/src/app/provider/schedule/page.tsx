import { PortalShell } from "@/components/layout/portal-shell";
import { PROVIDER_NAV } from "@/app/provider/nav";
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
      subtitle="Resource caps, calendar windows, accepted categories and blocked destinations. They are saved here but not sent to your machines yet: until then, the limits in config.toml on the machine apply."
      nav={PROVIDER_NAV}
      activeHref="/provider/schedule"
    >
      <ScheduleEditor />
    </PortalShell>
  );
}
