import { Shell } from "@/components/layout/shell";
import { Head } from "@/design";
import { AbusePanel } from "./panel";

export const metadata = { title: "Rules" };

/** The filter rules of antiabuse-svc, so that one of us can see what is blocked now. */
export default function AdminAbusePage() {
  return (
    <Shell>
      <Head
        title="Rules"
        lead="What ioGrid blocks now. There is no list yet of what the rules have caught."
        back={{ href: "/", word: "Today" }}
      />
      <div className="sec end">
        <AbusePanel />
      </div>
    </Shell>
  );
}
