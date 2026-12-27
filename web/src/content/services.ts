import { PRODUCTS, SOON, type Product, type SoonKey } from "@/content/products";

/**
 * What ioGrid is made of: five services, the same five in the same order on every page, for whoever uses one and for
 * whoever shares a computer. This is the one place with their names, what they are and how far they are. To add one,
 * to take one away or to change the order, change it here: the pages count, they do not write numbers.
 *
 * `today`: it runs, and people use it. `coming`: nobody can use it yet, so no page has a price or an order button for it.
 */
export type ServiceKey = "computers" | "models" | "vpn" | "phones" | "builds";
export type Mark = "today" | "coming";
export type System = "Windows" | "Linux" | "Mac";
export const SYSTEMS: System[] = ["Windows", "Linux", "Mac"];

export interface Service {
  key: ServiceKey;
  name: string;
  /** Its name where there is little room. */
  short: string;
  /** The line below its name. */
  line: string;
  /** One sentence for whoever uses it, and one for whoever shares a computer. */
  use: string;
  share: string;
  /** Which computers can do it, today or one day. */
  can: string;
  /** Its page for everybody, and the one for whoever is signed in. */
  page: string;
  mine: string;
  /** Under which word somebody is told that it is there. */
  tell?: SoonKey;
  mark: Mark;
}

const runs = (product: Product): Mark => (product.state === "available" || product.state === "by invitation" ? "today" : "coming");

export const SERVICES: Service[] = [
  {
    key: "computers",
    name: "Computers",
    short: "Computers",
    line: "Your program runs on them",
    use: "Your own program runs on somebody’s computer, for an hour or day and night.",
    share: "Somebody’s program runs in a locked part of your computer.",
    can: "Windows, Linux or Mac.",
    page: "/soon/box",
    mine: "/programs",
    tell: "box",
    mark: runs(PRODUCTS.containers),
  },
  {
    key: "models",
    name: "AI models",
    short: "AI",
    line: "Answers and speech",
    use: "It answers questions and turns speech into text.",
    share: "Your computer answers for others while you do not need it.",
    can: "Windows or Linux with a graphics card, or a strong Mac.",
    page: "/soon/gpu",
    mine: "/soon/gpu",
    tell: "gpu",
    mark: runs(PRODUCTS.gpu),
  },
  {
    key: "vpn",
    name: "VPN",
    short: "VPN",
    line: "Hide where you are",
    use: SOON.vpn.what,
    share: "Others go into the internet through your line, only if you say yes.",
    can: "Windows, Linux or Mac, also a small one.",
    page: "/soon/vpn",
    mine: "/soon/vpn",
    tell: "vpn",
    mark: "coming",
  },
  {
    key: "phones",
    name: "Phones",
    short: "Phones",
    line: "A phone in your browser",
    use: "An iPhone or an Android in your browser.",
    share: "Somebody’s phone runs on your Mac.",
    can: "Today a Mac with an Apple chip.",
    page: "/use/phones",
    mine: "/phones",
    mark: runs(PRODUCTS.phones),
  },
  {
    key: "builds",
    name: "App builds",
    short: "Builds",
    line: "Your code as a finished app",
    use: "Your code becomes an iPhone or Android app.",
    share: "Your Mac builds somebody’s app.",
    can: "Today a Mac with an Apple chip.",
    page: "/today",
    mine: "/builds",
    mark: runs(PRODUCTS.iosBuild),
  },
];

/** How a mark is written, everywhere. */
export const MARKS: Record<Mark, string> = { today: "Today", coming: "Coming" };

const COUNT = ["None", "One", "Two", "Three", "Four", "Five", "Six", "Seven"];
export const count = (n: number) => COUNT[n] ?? String(n);

/** "Two run today, by invitation. Three are coming." */
export function howMany(list = SERVICES): [today: string, coming: string] {
  const n = list.filter((s) => s.mark === "today").length;
  const rest = list.length - n;
  return [`${count(n)} ${n === 1 ? "runs" : "run"} today, by invitation.`, rest ? `${count(rest)} ${rest === 1 ? "is" : "are"} coming.` : ""];
}

/** The sentence beside every place where somebody may share his internet line. */
export const LINE_IS_YOURS = "Whether you may share your line depends on your country and your contract. You decide.";
