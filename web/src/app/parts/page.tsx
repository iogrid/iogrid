import type { Metadata } from "next";
import { notFound } from "next/navigation";

import { AllParts } from "./all-parts";

export const metadata: Metadata = { title: "The parts", robots: { index: false, follow: false } };

/** All parts of the design on one page, for whoever builds. A real installation does not have it. */
export default function PartsPage() {
  if (process.env.NODE_ENV !== "development" && process.env.IOGRID_PARTS_PAGE !== "1") notFound();
  return <AllParts />;
}
