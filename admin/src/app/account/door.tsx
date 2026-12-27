import { Top } from "@/components/layout/shell";
import { Head } from "@/design";

/** The page of somebody who is not in yet: the logo and one thing to do. It shows nothing of what is behind it. */
export const Door = ({ title, lead, children }: { title: string; lead?: string; children: React.ReactNode }) => (
  <div className="io min-h-screen">
    <Top />
    <main id="page">
      <Head title={title} lead={lead} />
      <div className="sec end">
        <div style={{ maxWidth: 440 }}>{children}</div>
      </div>
    </main>
  </div>
);
