import type { Metadata } from "next";
import { MarketingShell } from "@/components/marketing/marketing-shell";
import { PageHero } from "@/components/marketing/page-hero";

export const metadata: Metadata = {
  title: "Privacy notice",
  description:
    "What data iogrid collects, why, where it goes, how long we keep it, and how to exercise your GDPR / CCPA rights.",
};

// /privacy (Closes #462). Plain-language privacy notice describing
// each data flow + the GDPR / CCPA / Turkish KVKK obligations attached.

const LAST_UPDATED = "2026-12-25";

const SECTIONS = [
  {
    h: "1. Who we are",
    body: "iogrid is operated by Openova (Cayman Islands Foundation Companies Law, registration in progress). Contact for any privacy question: privacy@iogrid.org. EU representative: TBD before EU traffic onboarding.",
  },
  {
    h: "2. What we collect — providers",
    body: "If you install the iogrid daemon: machine fingerprint (OS, arch, CPU/GPU model), IP address while paired, bandwidth byte counters per workload, geolocation (country + region only, derived from your public IP via MaxMind GeoIP2), the address of a Solana wallet if you bind one. NOT collected: file contents, browsing history, account credentials for other services, microphone, camera, keystrokes. If your Mac runs demos of apps, a visitor's browser can connect straight to it, because that is faster. The visitor can then see the public IP address of your home, and look up from it your region and your internet provider.",
  },
  {
    h: "3. What we collect — customers",
    body: "Email address (for account creation), API keys you mint (hashed in DB), workload metadata (destination hostnames you proxy to, container image refs you run, build artifacts you produce), per-byte / per-second usage counters, payment-processor data (Stripe customer ID, Solana mint address for $GRID), workspace membership.",
  },
  {
    h: "4. What we collect — visitors of a demo",
    body: "Whoever opens a link to a demo needs no account. We keep that the demo was started, when, how long it ran and why it ended. The pictures, your touches and what you type pass through our service and are not stored there. The app itself can send what you type to its maker, like any app. Where your network allows it, your browser connects straight to the machine that runs the app. That machine, and with it the app and its maker, can then see your IP address. Our own programs use the address for this connection only and do not store it. If you do not want that, choose \"Send everything through iogrid instead\" before you press Start.",
  },
  {
    h: "5. What we do NOT do",
    body: "We do NOT sell or rent your data to third parties. We do NOT use your data to train AI models. We do NOT serve advertising. We do NOT correlate provider data with customer data (the matching layer routes traffic but the audit log never joins both sides for marketing purposes).",
  },
  {
    h: "6. Third-party processors",
    body: "Stripe (card payments, subscription billing — US, PCI-DSS), Solana on-chain ($GRID — public ledger by design), GitHub (OAuth login, container registry), AWS (S3-compatible bucket for build artifacts — region: eu-central-1), MaxMind (GeoIP2 country lookup — no PII shared), Stalwart self-hosted (mail), NextAuth + JWT (session cookies — server-side only), Google and Cloudflare (public STUN servers: they see your IP address when you use a demo of an app, unless you send everything through iogrid; when your Mac runs such a demo; and when you run the command iogrid vpn doctor, which asks them whether UDP gets through. They can see it while you run the provider daemon, which needs the address of your home so that customers cannot reach it: it asks our own servers first, and these two only when ours cannot see the address).",
  },
  {
    h: "7. Retention",
    body: "Account profile: retained until you delete it. Audit + transparency events: 90 days rolling. Invoice + tax records: 7 years (EU + Cayman tax law). Provider machine fingerprints: rotated quarterly. Backups: encrypted at rest, 30-day cold-storage TTL.",
  },
  {
    h: "8. Your rights (GDPR / CCPA / KVKK)",
    body: "You can request a copy of your data, deletion, correction, or processing-restriction at any time by emailing privacy@iogrid.org. Default response window: 30 days. The transparency feed shows your provider-side activity in real time; you can revoke any customer-side API key from /account/api-keys without contacting us.",
  },
  {
    h: "9. Security",
    body: "mTLS between every service. Secrets in OpenBao + external-secrets (no plaintext in the cluster, never in git). Container images cosign-signed + SBOM-published + Trivy-scanned at admission. Responsible-disclosure: security@iogrid.org; PGP key at iogrid.org/security.",
  },
  {
    h: "10. Changes",
    body: `This notice was last updated on ${LAST_UPDATED}. Material changes get an email to every active account + a banner on /account for 30 days before they take effect.`,
  },
];

export default function PrivacyPage() {
  return (
    <MarketingShell>
      <PageHero
        eyebrow="Legal"
        title="Privacy notice"
        subtitle={`What data iogrid collects, why, where it goes, how long we keep it, and how to exercise your GDPR / CCPA / KVKK rights. Last updated ${LAST_UPDATED}.`}
      />
      <section className="border-b border-border">
        <div className="mx-auto max-w-3xl px-6 py-16">
          <dl className="space-y-10">
            {SECTIONS.map((s) => (
              <div key={s.h}>
                <dt className="text-base font-semibold text-foreground">
                  {s.h}
                </dt>
                <dd className="mt-3 text-sm leading-relaxed text-muted-foreground">
                  {s.body}
                </dd>
              </div>
            ))}
          </dl>
        </div>
      </section>
    </MarketingShell>
  );
}
