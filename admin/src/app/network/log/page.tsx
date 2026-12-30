import { Shell } from "@/components/layout/shell";
import { Log } from "@/components/network/log";

export const metadata = { title: "What administrators did" };

/** What the people who look after ioGrid did. */
export default function LogPage() {
  return (
    <Shell here="network">
      <Log />
    </Shell>
  );
}
