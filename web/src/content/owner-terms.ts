import { BEFORE } from "@/content/before-switches";
import { OWNERS_ARE_PAID } from "@/content/products";

const LINE =
  "Your internet connection: from version 0.1.7 of the program on, it carries nobody's traffic but that of the builds and phones below until you switch on \"Share my internet\" at the computer itself. That opens step by step, and not where the law forbids a VPN or asks for a permit. Then people at our VPN go into the internet through your home. Before your yes you read there what that means, and you set how fast they are and how much they use in a month at most.";

const LINE_LATER =
  "Bandwidth, measured in bytes: sharing your internet connection is not open yet. From version 0.1.7 of the program on, it carries nobody's traffic but that of the builds and phones below until you switch it on. There is no cap yet.";

const provide = (line: string) =>
  `Only what you have switched on yourself, and you can stop the program at any time. ${line} Idle computing time: CPU and GPU cycles for containers, which are planned, and iOS builds on a Mac, by invitation and only with your yes.`;

const AI =
  " ioGrid's own AI models, for speech today, are not open to all customers yet; products of our own company use them. They come to your Mac only when you have said yes to them during the installation. They are programs of ours, never of a customer, and they run without a virtual machine, because inside one they are too slow. macOS locks each one in: it cannot open your files, and it has no network. It is sent a sound or a text and gives the answer; nothing of either stays on your Mac after the call. They also work while you use the Mac, and wait while a build or a phone runs on it. When you switch them off, they end and their files are deleted.";

const PHONES =
  "For the minutes of a phone in the browser, by invitation, you get the same share; what its customer pays to keep the data of the phone is not shared. ";

const SHARING =
  "Sharing your internet with people at our VPN earns nothing. Once your home was there for them for a day within a week, a month of the VPN costs you nothing, once in 30 days.";

const ADDRESS =
  " What people at our VPN visit through your home is not in that list, because nobody writes it down. For 31 days we can say which numbers of our VPN used your connection at a time. When a question about your address comes to you, write to support@iogrid.org: we answer it with you, and we stop whoever did wrong.";

/**
 * What an owner accepts, on /terms#owners. The date is that of the text. It is stored with his
 * question for the check of a Mac, so a changed text gets a new date. `switches`: see
 * programHasSwitches(). `homes`: see homesArePlaces(); without them nobody reads of people at our VPN in his home.
 */
export const ownerTermsVersion = (switches: boolean, homes: boolean) => (!switches ? "2026-12-26" : homes ? "2027-01-01" : TERMS_FOR_PROGRAMS);

/**
 * The first version that names AI and programs (TermsForPrograms in providers-svc): whoever answered an older one is asked
 * once. A later change asks nobody again. What it says of the internet connection is read before the yes to that.
 */
export const TERMS_FOR_PROGRAMS = "2026-12-28";

export const ownerTerms = (switches: boolean, homes: boolean) => [
  {
    h: "P1. Eligibility",
    body: "You can pair the iogrid daemon if you are 18+, legally responsible for the network connection you're sharing, and not located in an OFAC-sanctioned jurisdiction. You can run the daemon on hardware you own or have explicit permission to use.",
  },
  {
    h: "P2. What you're providing",
    body: `${switches ? provide(homes ? LINE : LINE_LATER) : BEFORE.provide} Such a build, or a phone that a customer uses in the browser, runs in a virtual machine of its own, which is deleted afterwards.${switches ? AI : ""} These terms apply to such work from its first job on, trials included. We never bill you.`,
  },
  {
    h: "P3. The check of your Mac",
    body: `${switches ? "Private apps, phones, and the sounds and texts for our own programs come" : "Private apps and phones come"} only to a Mac that ioGrid has checked. You ask for the check on your overview page. A person at ioGrid looks at it and answers there within a day, with the reason if it is a no. It is a yes when we have invited you and know you, when the Mac has the memory and the disk for the work, and when it runs the current version of the program. When you ask, you promise this: you do not look into the apps and data of customers, and you keep none of them. The yes holds for this Mac as long as it stays in your account. We can take it back, and then we tell you why.`,
  },
  {
    h: "P4. Your share",
    body: `${OWNERS_ARE_PAID} It is sent to the Solana wallet that you connect on your earnings page. ${switches ? PHONES : ""}Builds of your own earn nothing. ${switches && homes ? `${SHARING} Cash and a donation to a charity are planned.` : "Shared bandwidth is recorded in your account and not paid yet. Cash, a free VPN and a donation to a charity are planned."}`,
  },
  {
    h: "P5. Abuse",
    body: `What passes through your machine is listed at /provider/audit. You cannot block a single destination, category, customer or country yet; to refuse them, stop the program. The program lets customers reach the public internet only, never your machine or your home network. Customers answer for what they send, not you.${switches && homes ? ADDRESS : ""}`,
  },
  {
    h: "P6. Termination",
    body: "Either side can end this at any time. You can remove a machine from your account whenever you want: it gets no more work, and a build or a phone that runs on it ends. What it has earned stays yours. We can shut out a machine that breaks these terms.",
  },
];
