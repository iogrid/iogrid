import { PageOfLink, previewOf } from "../page-of-link";

export const metadata = previewOf("i");

/** Where the link for an app of somebody else leads: /install/i#<reference> (ADR 0005, section 6). */
export default function SharedAppPage() {
  return <PageOfLink at="i" />;
}
