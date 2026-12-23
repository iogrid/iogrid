import type { Metadata } from "next";
import { NotAvailableYet } from "@/components/marketing/not-available-yet";

export const metadata: Metadata = {
  title: "GPU jobs — not available yet",
  description:
    "Running customers' jobs on the graphics cards of home PCs and on Apple chips is planned and cannot be ordered yet.",
};

export default function GpuPage() {
  return (
    <NotAvailableYet
      eyebrow="GPU"
      title="Your jobs on idle graphics cards."
      plan="Jobs that may wait a little, such as embeddings or a batch of images, run on the graphics card or the Apple chip of somebody who chose this kind of work."
      missing={[
        "The provider program does not run GPU jobs yet. It refuses every such job.",
        "Containers come first, because a GPU job is a container with a graphics card.",
      ]}
    />
  );
}
