/**
 * What iogrid sells to customers: the one place with the name, the state and
 * the price of each kind of work. The pages, the menu, the footer, llms.txt and
 * the sitemap take them from here, in this order, and
 * src/test/what-we-sell.test.tsx holds every public page against it.
 *
 * Only work that is "available" can be ordered by everybody. Work "by invitation"
 * runs and costs its price, but who uses it is invited (#868): no page offers it
 * for order. Work that is "not open yet" is built and switched off, and "planned"
 * work is not built: both have no price, no key and no order button anywhere. A
 * state changes together with what makes the work run.
 */
export type Product = {
  name: string;
  /** Its page on this site. */
  page: string;
  /** What it is, in sentences that are true in its present state. */
  summary: string;
} & (
  | { state: "available"; price: string }
  | { state: "by invitation"; price: string }
  | OffProduct
);

/** Work that nobody can use today, with the page on GitHub that says how far it is. */
type OffProduct = { state: "not open yet" | "planned"; follow: string };

/**
 * What a customer pays for a started minute, in GRID, and how much of it is the owner's
 * (billing-svc has all of these). The first minutes of a phone's day have the full price, and all
 * others the low one: a day is the 24 hours from its first paid minute (ADR 0004, section 5).
 * That is so for a phone of "My phones". One behind a link is new for each guest: always the full price.
 */
export const MINUTE_GRID = 0.5;
const LOW_MINUTE_GRID = 0.01;
export const FIRST_MINUTES = 20;
export const OWNER_PERCENT = 85;

const MINUTE_PRICE = `${MINUTE_GRID} GRID per started minute`;
/** One number for so many minutes of a day, without what a computer adds to it. */
export const phoneDay = (minutes: number) =>
  Number(
    (Math.min(minutes, FIRST_MINUTES) * MINUTE_GRID + Math.max(minutes - FIRST_MINUTES, 0) * LOW_MINUTE_GRID).toFixed(4),
  );
/** What the owner of the Mac gets of it. */
export const ownerDay = (minutes: number) => Number(((phoneDay(minutes) * OWNER_PERCENT) / 100).toFixed(2));
/** The most that one day of a phone can cost. */
export const MAX_DAY = phoneDay(24 * 60);
/** Belongs to each price of a phone that gets cheaper, so that no page can leave it out. */
const byLink = (grid: string) => `; when others open it by a link, always ${grid} a minute`;
const ownerOf = (grid: number) => `${Number(((grid * OWNER_PERCENT) / 100).toFixed(4))} GRID`;

export const PRODUCTS = {
  phones: {
    name: "Phones in the browser",
    page: "/phone",
    summary:
      "Your Android app, or your iPhone app made for the simulator, on a phone that you use in your browser. The phone stays until you delete it.",
    state: "by invitation",
    price: `${MINUTE_GRID} GRID a minute for the first ${FIRST_MINUTES} minutes of a day, then ${LOW_MINUTE_GRID} GRID a minute${byLink(`${MINUTE_GRID} GRID`)}`,
  },
  iosBuild: {
    name: "iOS builds",
    page: "/today",
    summary:
      "Your Xcode project is built on a real Mac with an Apple chip, in a virtual machine of its own, and you download the finished app.",
    state: "by invitation",
    price: MINUTE_PRICE,
  },
  proxy: {
    name: "Residential proxy",
    page: "/soon/home",
    summary:
      "Not open yet: your requests leave through the internet connections of people who share theirs.",
    state: "not open yet",
    follow: "blob/main/docs/ledger/TRACKER.md#being-built",
  },
  containers: {
    name: "Computers",
    page: "/soon/box",
    summary: "Not open yet: your own program, packed as a container, runs on other people's computers: Windows, Linux and Mac.",
    state: "not open yet",
    follow: "issues/864",
  },
  gpu: {
    name: "AI models",
    page: "/soon/gpu",
    summary: "Not open yet: answers and speech to text from models that run on other people's graphics cards.",
    state: "not open yet",
    follow: "issues/864",
  },
} as const satisfies Record<string, Product>;

/** Opening an address through a home: nothing on a page for who is signed in leads there before it has a price. */
export const ADDRESSES_OPEN = "price" in (PRODUCTS.proxy as Product);

/**
 * The VPN is a thing of its own: an app for the iPhone, for invited people, a command for Linux from our signed
 * repositories (outside/linux-steps.tsx), and a package for the Mac and one for Windows, each once there is an
 * address for it (lib/hosts.ts). Nobody earns with it:
 * the places are computers of ours. When people share their own line, it becomes one of the products above.
 */
export const VPN = {
  page: "/vpn",
  /** As installer/macos/vpn/distribution.xml asks for it. */
  macNeeds: "macOS 13 or later, with an Apple or an Intel chip.",
  linuxNeeds: "For Debian, Ubuntu, Fedora, and Red Hat with its family.",
  /** As installer/windows/vpn asks for it. */
  windowsNeeds: "Windows 10 or 11, with a processor of Intel or AMD.",
  /** What everybody has in a month without paying (vpn-svc has it). */
  freeGB: 2,
  /** What a month without a limit costs, in GRID (billing-svc has it, item vpn_month). */
  monthPrice: 60,
} as const;
/**
 * Whether the program for the Mac that people get today can use a paid month: it takes the code from 0.1.23 on.
 * That there is an address to load it from (macVpnDownloadUrl) says nothing about that.
 */
export const MAC_USES_MONTH: boolean = true;
export const VPN_MONTH = `A month without a limit costs ${VPN.monthPrice} GRID`;

/**
 * Whose the computers are that the VPN leads through: one sentence for the page about privacy, for that of the app and
 * for its licence. `homes`: the homes of other people are places too, see homesArePlaces().
 */
export const exitsAre = (homes: boolean) =>
  homes
    ? "one of our own in a data center, or, if you choose a home, that of somebody who shares their connection and has said yes to it."
    : "one of our own in a data center today. Later there are also homes of people who share their connection, each only after a yes of its owner.";

export const ALL_PRODUCTS: Product[] = Object.values(PRODUCTS);

/** What 1 GRID costs (billing-svc has it). */
export const GRID_DOLLARS = 0.08;
export const GRID_PRICE = `${GRID_DOLLARS} US dollars`;
/** What the saved data of a phone costs, open or paused. All of it is ours. */
export const KEEPING_PRICE = "0.1 GRID a day for each started GB";
/** Without tokens for it, what is saved in a phone stays at least so many days (ADR 0008, section 3). */
export const KEPT_DAYS = 30;
/** The price of a phone in examples. */
export const PHONE_EXAMPLES = `One hour a day is ${phoneDay(60)} GRID a day, and a phone that is never closed is ${phoneDay(24 * 60)} GRID a day; when others open it by a link, each hour is ${60 * MINUTE_GRID} GRID.`;
/** Why a phone lasts longer than a build for the same tokens. */
export const PHONE_IS_CHEAPER = `After the first ${FIRST_MINUTES} minutes of its day, a phone of “My phones” costs only ${LOW_MINUTE_GRID} GRID a minute.`;
/** Where only a link is spoken of. */
export const LINK_PRICE = `${MINUTE_GRID} GRID a minute`;

/** What the owner of a Mac gets of each paid minute, as a share and in GRID. */
export const OWNER_SHARE = `${OWNER_PERCENT}%`;
export const OWNER_MINUTE = ownerOf(MINUTE_GRID);
/** What a phone brings him: "A phone brings …". */
export const OWNER_PHONE = `${OWNER_MINUTE} a minute for the first ${FIRST_MINUTES} minutes of its day, then ${ownerOf(LOW_MINUTE_GRID)} a minute${byLink(OWNER_MINUTE)}`;

/** Stands wherever a page speaks of $GRID that is paid or bought. */
export const TEST_NETWORK = "ioGrid runs on a test network, and its $GRID has no value.";
/** The same on the new pages. */
export const TEST_MONEY = "Today it is test money: it pays here, and is not real money yet.";
/** The one kind of work that is paid out; shared bandwidth is only recorded (ADR 0009). */
export const OWNERS_ARE_PAID = `The owner of a Mac gets ${OWNER_SHARE} of what a customer pays for a build on it, in $GRID on a test network, without value.`;
/** Who can use it today. */
export const CLOSED = "ioGrid is closed: who is invited signs in.";
/** Where somebody without an invitation asks for one. */
export const ASK_FOR_INVITATION = "https://manassa.om/#contact";
/** Where a customer with an invitation makes and opens his phones. */
export const MY_PHONES = "/phones";

/**
 * What nobody can use yet, as /soon/… and the list of what is not open yet say it: without a price
 * and without a day. identity-svc knows the same words for "Tell me when".
 */
export const SOON = {
  vpn: {
    // The Mac is not named: whether it has the VPN is a setting, and /soon/vpn says it. So it is with Windows (lib/soon.ts).
    name: "VPN for more devices",
    what: "Go online from another country on Windows and Android too.",
    closed: "The VPN for more devices is not open yet.",
    opens: "the VPN opens for more devices",
    more: [
      ["The iPhone has it already", "By invitation, with places all over the world."],
      ["One month for all of them", "A paid month counts for five devices, whichever they are."],
      ["No date yet", "We say it when we know it."],
    ],
  },
  box: {
    name: "Computers",
    what: "A website, a bot or your AI assistant, day and night, on somebody else’s computer.",
    closed: "Computers are not open yet.",
    opens: "computers open",
    more: [
      ["From the same balance", "One balance pays for all of ioGrid."],
      ["No price and no date yet", "We say both before they open."],
    ],
  },
  gpu: {
    name: "AI models",
    what: "Answers, pictures and speech, made on somebody else’s computer.",
    closed: "AI models are not open yet.",
    opens: "AI models open",
    more: [
      ["From the same balance", "One balance pays for all of ioGrid."],
      ["No price and no date yet", "We say both before they open."],
    ],
  },
  home: {
    name: "Internet for companies",
    what: "See a website as a home sees it.",
    closed: "Internet for companies is not open yet.",
    opens: "internet for companies opens",
    more: [
      ["Only through homes that said yes", "Owners switch it on themselves, and can switch it off."],
      ["No price and no date yet", "We say both when we know them."],
    ],
  },
} as const;
export type SoonKey = keyof typeof SOON;
export const SOON_KEYS = Object.keys(SOON) as SoonKey[];

/**
 * What a Mac needs to build apps and to run phones for customers, in GB. The program has
 * the same limits (daemon/crates/workload-ios), and so has the question of the installer,
 * which src/test/mac-needs.test.ts holds against these.
 */
export const MAC_NEEDS = {
  macos: 15,
  memory: 16,
  /** Of the memory, while a build or a phone runs. */
  memoryInUse: 8,
  /**
   * With less memory, and at least this, a Mac runs Android phones and nothing else, one at a time.
   * Older programs than `since` run nothing on it.
   */
  phones: { memory: 8, memoryInUse: 4, processorsInUse: 4, since: "0.1.9" },
  /** Every Mac with an Apple chip has them; a virtual one may not. */
  processors: 6,
  /**
   * Free space at the start, what stays taken, and what is downloaded once: with an Xcode of
   * its own, and without.
   */
  withXcode: { free: 90, taken: 50, loaded: 36 },
  withoutXcode: { free: 125, taken: 85, loaded: 69 },
  android: { free: 45, taken: 5 },
} as const;

/** Of a Mac that runs Android phones alone. The program and the installer say the same. */
export const onlyPhones = (memory: number) =>
  `This Mac has ${memory} GB: it runs Android phones. Building apps and iPhones need ${MAC_NEEDS.memory}.`;
/** Where there is one Mac and nobody knows it yet. */
export const PHONES_ALONE = `${MAC_NEEDS.phones.memory} GB for Android phones alone`;

/** Of a machine that is too small for builds and phones. The installers say the same. */
export const READY_FOR_NETWORK =
  "It is ready for sharing its network; that is not open yet, and you switch it on yourself when it is. Until then it earns nothing.";
/** `needs`: what it lacks for them, and what it has. */
export const tooSmall = (needs: string) =>
  `Building apps and running phones needs ${needs}. ${READY_FOR_NETWORK}`;

/** The same in words. The installer for Macs says them too. */
export const MAC_NEEDS_WORDS = `an Apple chip, macOS ${MAC_NEEDS.macos} or newer and ${MAC_NEEDS.memory} GB of memory; with ${MAC_NEEDS.phones.memory} GB it runs Android phones alone. Free space: ${MAC_NEEDS.android.free} GB for Android, ${MAC_NEEDS.withXcode.free} GB for the iPhone, or ${MAC_NEEDS.withoutXcode.free} GB if Xcode is not on it. A Mac that has less is connected all the same. ${READY_FOR_NETWORK}`;

const UNLESS = "carries nobody's traffic unless you switch that on, and that is not open yet.";
/** The program that has this switch. Who has an older one reads the sentences below too. */
export const SINCE = "That is so from version 0.1.7 of the program on.";
/** What owners read on their internet connection. */
export const CONNECTION = `Your internet connection ${UNLESS} ${SINCE}`;
/** The same where builds and phones can run: they use it too. The installer for Macs says it as well. */
export const CONNECTION_OF_A_MAC = `Apart from the builds and phones that you allow, your internet connection ${UNLESS} ${SINCE}`;

/** The name, with the state behind it as long as not everybody can order the work. */
export function label(product: Product): string {
  return product.state === "available"
    ? product.name
    : `${product.name} (${product.state})`;
}

/** The sentence beside every place where somebody may share his internet line. */
export const LINE_IS_YOURS = "Whether you may share your line depends on your country and your contract. You decide.";
