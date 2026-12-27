import { Shell } from "@/components/layout/shell";
import { Everybody } from "@/components/people/everybody";

export const metadata = { title: "People" };

/** People: look for somebody or something, and the way to everything of theirs. */
export default function PeoplePage() {
  return (
    <Shell here="people">
      <Everybody />
    </Shell>
  );
}
