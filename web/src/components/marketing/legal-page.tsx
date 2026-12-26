import { Words } from "@/outside/frame";

/** The texts for our apps on the mobile, until a lawyer has written the last version. */
export function LegalPage({ title, lastUpdated, children }: { title: string; lastUpdated: string; children: React.ReactNode }) {
  return (
    <Words
      title={title}
      lead={`Last updated ${lastUpdated}. This is a first version: a lawyer writes the last one before ioGrid takes real money.`}
    >
      {children}
    </Words>
  );
}
