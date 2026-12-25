import { notFound } from "next/navigation";

export const metadata = { title: "This link is not whole", robots: { index: false, follow: false } };

/** Whatever else stands below /install/. It is a 404: a mistyped install command must not get a page. */
export default function NoLinkPage() {
  notFound();
}
