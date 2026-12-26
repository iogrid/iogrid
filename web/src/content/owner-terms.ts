import { OWNERS_ARE_PAID } from "@/content/products";

/**
 * The date of the text below. It is stored with what an owner accepts when he asks for the check
 * of a Mac, so a changed text gets a new date.
 */
export const OWNER_TERMS_VERSION = "2026-12-26";

/** What an owner accepts, on /terms#owners. */
export const OWNER_TERMS = [
  {
    h: "P1. Eligibility",
    body: "You can pair the iogrid daemon if you are 18+, legally responsible for the network connection you're sharing, and not located in an OFAC-sanctioned jurisdiction. You can run the daemon on hardware you own or have explicit permission to use.",
  },
  {
    h: "P2. What you're providing",
    body: "Bandwidth, measured in bytes. There is no cap yet: a machine passes on customer traffic as long as the iogrid program on it runs, and you can stop the program at any time. Idle computing time as well: CPU and GPU cycles for containers, which are planned, and iOS builds on a Mac, by invitation and only with your yes. Such a build, or a phone that a customer uses in the browser, runs in a virtual machine of its own, which is deleted afterwards. These terms apply to such work from its first job on, trials included. We never bill you.",
  },
  {
    h: "P3. The check of your Mac",
    body: "Private apps and phones come only to a Mac that ioGrid has checked. You ask for the check on your overview page. A person at ioGrid looks at it and answers there within a day, with the reason if it is a no. It is a yes when we have invited you and know you, when the Mac has the memory and the disk for the work, and when it runs the current version of the program. When you ask, you promise this: you do not look into the apps and data of customers, and you keep none of them. The yes holds for this Mac as long as it stays in your account. We can take it back, and then we tell you why.",
  },
  {
    h: "P4. Your share",
    body: `${OWNERS_ARE_PAID} It is sent to the Solana wallet that you connect on your earnings page. Builds of your own earn nothing. Shared bandwidth is recorded in your account and not paid yet. Cash, a free VPN and a donation to a charity are planned.`,
  },
  {
    h: "P5. Abuse",
    body: "Every byte you relay is logged in your transparency feed (/provider/audit). You cannot block a single destination, category, customer or country yet; to refuse them, stop the program. We default-deny NCMEC + PhishTank + Google Safe Browsing categories on your behalf. You are NOT liable for customer-initiated traffic that bypassed our default-deny.",
  },
  {
    h: "P6. Termination",
    body: "Either party can terminate at any time. You can remove a machine from your account whenever you want: it gets no more work, and what runs on it for a customer ends. What it has earned stays yours. We can suspend a provider if abuse logs show your machine was the source of a confirmed policy violation (rare; <0.01% of pairs over history).",
  },
];
