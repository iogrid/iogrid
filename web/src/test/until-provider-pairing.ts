/**
 * Sentences that still name containers, GPU jobs or iOS builds without their
 * state, on lines that the open branch for adding a machine rewrites as well.
 * what-we-sell.test.tsx lets exactly these pass, and fails as soon as one of
 * them is gone from its page: then it is taken out here, and the page has no
 * exception any more.
 */
export const UNTIL_PROVIDER_PAIRING: Record<string, string[]> = {
  // app/layout.tsx: description and structured data
  layout: [
    "iogrid turns idle home PCs and Macs into a shared, schedulable fleet: residential proxy, Docker and GPU compute and iOS build CI for customers, and cash, a free VPN or $GRID for providers.",
    "Provider app and VPN: share idle bandwidth and compute for cash, a free VPN or $GRID, and use the mesh VPN (free 2 GB a month).",
  ],
  "/": [
    // app/page.tsx: subtitle and cards. The three buttons stand next to the subtitle.
    "Share idle bandwidth, CPU, GPU, or a few hours of Mac time.",
    "Block category",
    "Block customer",
    "Block destination",
    "Docker compute",
    "Run OCI containers on home Linux + Mac providers.",
    "gVisor-isolated.",
    "GPU inference",
    "Consumer GPUs (4090, 5090, Apple Silicon MLX) for batch inference + fine-tuning.",
    // components/marketing-rich/ComparisonTable.tsx: the row of iogrid says "Yes" everywhere.
    "iogrid covers all of them, plus the iOS-build wedge no one else has touched.",
    "iOS build CI",
  ],
  // app/providers/page.tsx
  "/providers": [
    "iogrid pays you for idle bandwidth, CPU, GPU, or Xcode hours on hardware you already own.",
    "Workloads: bandwidth proxy, Docker compute, GPU inference if you have a 4090 / 5090.",
    "Sharing 30 GB + 4 idle Xcode hours per day: roughly $154 / month combined (bandwidth + iOS-build CI), or proportional VPN + $GRID.",
    "Always-on Linux box with spare CPU + bandwidth budget runs Docker workloads, GPU inference, and the bandwidth proxy continuously.",
    "Choose which categories your hardware can serve — e-commerce monitoring, SEO scraping, ad verification, AI training data, GPU inference, iOS builds.",
    "By default the daemon runs in idle-only mode (5-minute threshold), with a 30% CPU cap and a 25% memory cap.",
    "CPU and GPU workloads draw real power — the dashboard estimates draw against your declared local kWh price so you can see if a workload is net-positive for you.",
    "Most providers cap CPU / GPU workloads to night-time hours where draw is cheapest.",
  ],
  // app/welcome/page.tsx
  "/welcome": [
    "Donate spare CPU, GPU, and bandwidth.",
    "Bandwidth proxy, Docker, GPU inference, native macOS iOS-build CI.",
    "Customer . Build with iogrid services. . Bandwidth proxy, Docker, GPU inference, native macOS iOS-build CI. SDKs in TS / Python / Go / Java. Pay by usage. . Start building →",
  ],
  // app/llms.txt/route.ts, first paragraph
  "/llms.txt": [
    "Customers buy residential proxy, Docker and GPU compute and iOS build CI; providers earn cash, a free VPN, $GRID or a charity donation.",
  ],
};
