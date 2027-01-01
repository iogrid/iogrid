import type { Metadata } from "next";

import { Outside } from "@/outside/frame";
import { WhatWorksToday } from "@/outside/sections";

export const metadata: Metadata = {
  title: "What works today",
  description: "What you can do with ioGrid today, for everybody or by invitation, and what is not open yet.",
};

export default function TodayPage() {
  return (
    <Outside>
      <div className="page-top" />
      <WhatWorksToday page />
    </Outside>
  );
}
