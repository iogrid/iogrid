import { PageOfLink, previewOf } from "../page-of-link";

export const metadata = previewOf("b");

/** Where the link for an app of one's own leads: /install/b#<reference> (ADR 0005, section 6). */
export default function OwnAppPage() {
  return <PageOfLink at="b" />;
}
