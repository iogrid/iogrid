import { LINE_IS_YOURS, MAC_NEEDS } from "@/content/products";

/**
 * What an owner says yes to when he lets work of others run on his Mac. The question in the
 * Terminal and the window of the application there (daemon/crates/core/src/services/parts.rs)
 * have the same words: src/test/mac-needs.test.ts holds them against each other.
 */
export const OWNER_YES = [
  "Programs of people whom you do not know run on this Mac. Each one runs in a closed virtual machine that is deleted afterwards. It uses your internet line, but it reaches neither this Mac nor the other devices in your home.",
  `While a build or a phone runs, it takes ${MAC_NEEDS.memoryInUse} GB of memory and most of the processors.`,
  "First the Mac prepares itself, for an hour or more. It gets orders only while it is awake.",
  "Private apps and phones come only after ioGrid has checked this Mac.",
  "ioGrid keeps itself up to date on this Mac. An update never switches anything on.",
  "Two tools are installed for it, Tart and Softnet. Softnet, which keeps the builds away from your home network, gets administrator rights.",
] as const;

const { phones } = MAC_NEEDS;
const [PROGRAMS, , PREPARES, , UPDATES] = OWNER_YES;
/** The same of a Mac that runs Android phones and nothing else. */
export const OWNER_YES_PHONES = [
  PROGRAMS,
  `While a phone runs, it takes ${phones.memoryInUse} GB of memory and up to ${phones.processorsInUse} processors. One runs at a time, and no new one begins while macOS is short of memory.`,
  PREPARES,
  "Phones come only after ioGrid has checked this Mac.",
  UPDATES,
  "Two tools are installed for it, Tart and Softnet. Softnet, which keeps the phones away from your home network, gets administrator rights.",
] as const;

/**
 * What an owner says yes to when people at our VPN go out through his home. The program asks in the same words
 * (`means` in daemon/crates/core/src/sharing.rs): src/test/share-yes.test.ts holds them against each other.
 */
export const shareYes = (mbits: number, gb: number) => [
  "People whom you do not know go into the internet through this computer. Websites see the address of your home, as if somebody in your home were there. So does a website that knows you by your line alone and asks for no password, as some internet companies do for their customers.",
  "They reach neither this computer nor the other devices in your home, and they can send no mail. Only what a browser and ordinary apps need goes out. The program on this computer holds that, whatever anybody sends.",
  `Together they get at most ${mbits} Mbit/s and ${gb} GB in a month, and they go slower while somebody in your home needs the line. If somebody on the internet sends them more than that, your line is fuller for some seconds.`,
  "The address is yours, so a question about it can come to you. Write to support@iogrid.org then: for 31 days we can say which numbers of our VPN were here at that time, and we stop whoever did wrong. Nobody writes down what they visit.",
  LINE_IS_YOURS,
  "It runs only in the network in which you say yes, and on a laptop only on the charger. In another network it ends within 15 seconds. You can stop at any time, here or on the website, and it ends at once.",
  "You earn nothing with it. Once your home was there for a day within a week, a month of the VPN costs you nothing, once in 30 days.",
];

/** The switch has the name that it has on the Mac itself (`iogridd services`). */
export const STAY_AWAKE = "Stay awake on the charger";
export const STAYS_AWAKE = "While it is plugged in it stays awake by itself, and its screen goes dark as before.";

export const NO_VALUE_TODAY = "GRID is on a test network and has no value today.";

/** What the iPhone takes of the disk. A Mac without an Xcode fetches a larger image. */
export function iphoneTakes(xcode: boolean): string {
  const { free, taken, loaded } = xcode ? MAC_NEEDS.withXcode : MAC_NEEDS.withoutXcode;
  return xcode
    ? `It takes ${taken} GB of the disk for good, ${free} GB have to be free now, and about ${loaded} GB are downloaded once.`
    : `It takes up to ${taken} GB of the disk for good, ${free} GB have to be free now, and up to ${loaded} GB are downloaded once.`;
}

export const ANDROID_TAKES = `It takes ${MAC_NEEDS.android.taken} GB of the disk for good, and ${MAC_NEEDS.android.free} GB have to be free now. Apple's Rosetta is installed with it, under Apple's licence.`;
