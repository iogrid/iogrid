/** /vpn and the pages that lead to it: what each device gets, with the packages for the Mac, Windows and Android and without them. */
import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import HelpPage from "@/app/help/page";
import InstallPage from "@/app/install/page";
import EulaPage from "@/app/legal/mobile-eula/page";
import AppPrivacyPage from "@/app/legal/mobile-privacy/page";
import { GET as llms } from "@/app/llms.txt/route";
import PrivacyPage from "@/app/privacy/page";
import sitemap from "@/app/sitemap";
import SoonPage, { generateMetadata as soonMetadata } from "@/app/soon/[what]/page";
import TermsPage from "@/app/terms/page";
import TodayPage from "@/app/today/page";
import VpnPage, { generateMetadata } from "@/app/vpn/page";
import { androidVpnDownloadUrl, macVpnDownloadUrl, windowsVpnDownloadUrl } from "@/lib/hosts";
import { Cards } from "@/outside/cards";

const asked = vi.hoisted(() => ({ agent: "", signedIn: false }));
vi.mock("next/headers", () => ({
  headers: async () => new Headers({ "user-agent": asked.agent }),
  cookies: async () => ({ getAll: () => (asked.signedIn ? [{ name: "authjs.session-token" }] : []) }),
}));
vi.mock("@/lib/auth", () => ({ auth: async () => (asked.signedIn ? { user: { email: "ann@example.org" } } : null) }));
const macUses = vi.hoisted(() => ({ month: true }));
vi.mock("@/content/products", async (original) => ({
  ...(await original<object>()),
  get MAC_USES_MONTH() {
    return macUses.month;
  },
}));

const PKG = "https://releases.example.org/latest/iogrid-vpn.pkg";
const APK = "https://releases.example.org/latest/iogrid-vpn.apk";
const MSI = "https://releases.example.org/latest/iogrid-vpn-windows-x64.msi";
const MAC = { userAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)", platform: "MacIntel", maxTouchPoints: 0 };
const IPAD = { ...MAC, maxTouchPoints: 5 };
const IPHONE = { userAgent: "Mozilla/5.0 (iPhone; CPU iPhone OS 26_1 like Mac OS X)", platform: "iPhone", maxTouchPoints: 5 };
const LINUX = { userAgent: "Mozilla/5.0 (X11; Ubuntu; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0", platform: "Linux x86_64", maxTouchPoints: 0 };
const WINDOWS = { userAgent: "Mozilla/5.0 (Windows NT 10.0; Win64; x64)", platform: "Win32", maxTouchPoints: 0 };
const ANDROID = { userAgent: "Mozilla/5.0 (Linux; Android 10; K)", platform: "Linux armv81", maxTouchPoints: 5 };

/** The page as the server sends it to this device. */
async function fromTheServer(device: typeof MAC) {
  asked.agent = device.userAgent;
  const html = document.createElement("div");
  html.innerHTML = renderToStaticMarkup(await VpnPage({ searchParams: Promise.resolve({}) }));
  return html;
}
/** And as the browser of this device has it in the end. */
async function open(device = WINDOWS, query: { on?: string } = {}) {
  vi.stubGlobal("navigator", device);
  asked.agent = device.userAgent;
  return render(await VpnPage({ searchParams: Promise.resolve(query) })).container;
}
const hero = (page: Element) => page.querySelector<HTMLElement>(".hero")!;
const first = (page: Element) => hero(page).querySelector(".row a")!;
const part = (page: Element, id: string) => page.querySelector<HTMLElement>(`#${id}`)!;
/** What the card of the VPN on the first page says of it. */
const onTheFront = () => render(<Cards />).container.querySelector("#vpn .st")!.textContent;
const row = (page: Element, name: string) => within(part(page, "devices")).getByText(name, { selector: "b" }).closest("li")!;

beforeEach(() => vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("offline"))));
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
  vi.restoreAllMocks();
  macUses.month = true;
  asked.signedIn = false;
});

describe("the package for the Mac", () => {
  it("has only an address that a browser can load from safely", () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    vi.spyOn(console, "warn").mockImplementation(() => {});
    for (const [value, url] of [
      ["", ""],
      [PKG, PKG],
      ["http://releases.example.org/latest/iogrid-vpn.pkg", ""],
      ["https://somebody:secret@releases.example.org/iogrid-vpn.pkg", ""],
      ["/latest/iogrid-vpn.pkg", ""],
      ["javascript:alert(1)", ""],
    ]) {
      vi.stubEnv("IOGRID_MAC_VPN_DOWNLOAD_URL", value);
      vi.stubEnv("IOGRID_ANDROID_VPN_DOWNLOAD_URL", value);
      expect(macVpnDownloadUrl(), value).toBe(url);
      expect(androidVpnDownloadUrl(), value).toBe(url);
    }
  });

  it("is on no page while there is no address for it, also when there is one of the big package", async () => {
    vi.stubEnv("IOGRID_MAC_DOWNLOAD_URL", "https://releases.example.org/latest/iogrid.pkg");
    const page = await open(MAC);
    expect(page.innerHTML).not.toMatch(/\.pkg|#mac\b|Download/);
    expect(part(page, "mac")).toBeNull();
    expect(row(page, "Mac")).toHaveTextContent(/Coming\.\s*Tell me when/);
    expect(within(row(page, "Mac")).getByRole("link")).toHaveAttribute("href", "/soon/vpn");
    expect(page).not.toHaveTextContent(/A Mac cannot use it|on the Mac as a download/);
    expect(generateMetadata().description).toBe("Go online from another country: on the iPhone by invitation, on Linux from our signed repository.");

    expect(renderToStaticMarkup(await InstallPage({ searchParams: Promise.resolve({}) }))).not.toContain("/vpn#mac");
    expect(renderToStaticMarkup(await SoonPage({ params: Promise.resolve({ what: "vpn" }) }))).toContain("on the Mac, Windows and Android too.");
    const today = renderToStaticMarkup(<TodayPage />);
    expect(today).toContain("The VPN on your iPhone and Linux");
    expect(today).toContain("The VPN on Linux is open for everybody, the rest is by invitation.");
    expect(onTheFront()).toBe("VPN Runs today");
  });

  it("is on all of them once there is one", async () => {
    vi.stubEnv("IOGRID_MAC_VPN_DOWNLOAD_URL", PKG);
    const page = await open();
    expect(within(row(page, "Mac")).getByRole("link", { name: "Download for Mac" })).toHaveAttribute("href", PKG);
    expect(row(page, "Mac")).toHaveTextContent("macOS 13 or later, with an Apple or an Intel chip.");
    expect(generateMetadata()).toEqual({
      title: "VPN: online from another country",
      description: "Go online from another country: on the iPhone by invitation, on the Mac as a download, on Linux from our signed repository.",
    });

    const install = document.createElement("div");
    install.innerHTML = renderToStaticMarkup(await InstallPage({ searchParams: Promise.resolve({}) }));
    expect(within(install.querySelector<HTMLElement>("#mac")!).getByRole("link", { name: /^There is a small package for that/ })).toHaveAttribute("href", "/vpn#mac");
    const soon = renderToStaticMarkup(await SoonPage({ params: Promise.resolve({ what: "vpn" }) }));
    expect(soon).toContain('href="/vpn#mac"');
    expect(soon).not.toContain("on the Mac, Windows");
    const today = renderToStaticMarkup(<TodayPage />);
    expect(today).toContain("The VPN on your iPhone, Mac and Linux");
    expect(today).toContain("The VPN on a Mac and Linux is open for everybody, the rest is by invitation.");
    expect(onTheFront()).toBe("VPN Runs today");
  });

  it("asks for what the page says", () => {
    const asks = readFileSync(path.join(process.cwd(), "../installer/macos/vpn/distribution.xml"), "utf8");
    expect(asks).toContain('<os-version min="13.0"/>');
    expect(asks).toContain('hostArchitectures="arm64,x86_64"');
  });
});

describe("the app for Android", () => {
  const soon = async () => {
    const page = document.createElement("div");
    page.innerHTML = renderToStaticMarkup(await SoonPage({ params: Promise.resolve({ what: "vpn" }) }));
    return page;
  };

  it("is on no page while there is no address for it, also when there is one for the Mac", async () => {
    vi.stubEnv("IOGRID_MAC_VPN_DOWNLOAD_URL", PKG);
    const page = await open(ANDROID);
    expect(row(page, "Android")).toHaveTextContent(/Coming\.\s*Tell me when/);
    expect(part(page, "android")).toBeNull();
    expect(first(page)).toHaveAttribute("href", "#devices");
    expect(page.innerHTML).not.toMatch(/\.apk|Download for Android/);
    expect(await soon()).toHaveTextContent("on Windows and Android too.");
    expect(renderToStaticMarkup(<TodayPage />)).not.toContain("Android phone is open");
  });

  it("is on all of them once there is one, with what the phone asks", async () => {
    vi.stubEnv("IOGRID_ANDROID_VPN_DOWNLOAD_URL", APK);
    const page = await open();
    expect(within(row(page, "Android")).getByRole("link", { name: "Download for Android" })).toHaveAttribute("href", APK);
    expect(row(page, "Android")).toHaveTextContent("Android 10 or later.");
    for (const fact of ["“iogrid-vpn.apk”", "whether your browser may install apps", "whether the app may set up a VPN", "The app tells you when there is one."])
      expect(part(page, "android")).toHaveTextContent(fact);
    expect(generateMetadata().description).toBe("Go online from another country: on the iPhone by invitation, on Android as a download, on Linux from our signed repository.");
    expect(within(await soon()).getByRole("link", { name: /^See how.* Android phone$/ })).toHaveAttribute("href", "/vpn#android");
    const today = renderToStaticMarkup(<TodayPage />);
    expect(today).toContain("The VPN on your iPhone, Android phone and Linux");
    expect(today).toContain("The VPN on an Android phone and Linux is open for everybody, the rest is by invitation.");
    expect(onTheFront()).toBe("VPN Runs today");
  });

  it("stands beside those for the Mac and Windows, and then nobody is told to wait for one", async () => {
    vi.stubEnv("IOGRID_MAC_VPN_DOWNLOAD_URL", PKG);
    vi.stubEnv("IOGRID_WINDOWS_VPN_DOWNLOAD_URL", MSI);
    vi.stubEnv("IOGRID_ANDROID_VPN_DOWNLOAD_URL", APK);
    const page = await open(IPAD);
    expect(hero(page)).toHaveTextContent("For the Mac, Windows, Android and Linux, and for the iPhone by invitation.");
    expect(page).toHaveTextContent("use it on the iPhone, the Mac, Windows, Android and Linux with one code.");
    expect(part(page, "devices")).not.toHaveTextContent("Coming.");
    expect(generateMetadata().description).toContain("on the iPhone by invitation, on the Mac, on Windows and on Android as a download, on Linux");
    const today = renderToStaticMarkup(<TodayPage />);
    expect(today).toContain("The VPN on your iPhone, Mac, Windows PC, Android phone and Linux");
    expect(today).toContain("The VPN on a Mac, Windows, an Android phone and Linux is open for everybody");
    for (const list of [today, await llms().text(), JSON.stringify(sitemap())]) {
      expect(list).not.toContain("/soon/vpn");
      expect(list).toContain("/soon/gpu");
    }
    await expect(SoonPage({ params: Promise.resolve({ what: "vpn" }) })).rejects.toMatchObject({ digest: expect.stringMatching(/^NEXT_REDIRECT;.*;\/vpn;/) });
  });

  it("goes to what the phone asks after the click", async () => {
    vi.stubEnv("IOGRID_ANDROID_VPN_DOWNLOAD_URL", APK);
    const page = await open(ANDROID);
    for (const link of within(page).getAllByRole("link", { name: "Download for Android" })) {
      window.addEventListener("click", (e) => e.preventDefault(), { once: true });
      fireEvent.click(link);
      expect(within(part(page, "android")).getByRole("heading", { level: 2 })).toHaveFocus();
    }
  });

  it("asks for what the page says", () => {
    expect(readFileSync(path.join(process.cwd(), "../mobile/android/app/build.gradle.kts"), "utf8")).toContain("minSdk = 29");
  });
});

describe("the package for Windows", () => {
  it("has only an address that a browser can load from safely", () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    for (const [value, url] of [["", ""], [MSI, MSI], [MSI.replace("https", "http"), ""], ["/latest/iogrid-vpn-windows-x64.msi", ""]]) {
      vi.stubEnv("IOGRID_WINDOWS_VPN_DOWNLOAD_URL", value);
      expect(windowsVpnDownloadUrl(), value).toBe(url);
    }
  });

  it.each(["", PKG])("is on no page while there is no address for it, with the package for the Mac %j", async (pkg) => {
    vi.stubEnv("IOGRID_MAC_VPN_DOWNLOAD_URL", pkg);
    const page = await open(WINDOWS);
    expect(page.innerHTML).not.toMatch(/\.msi|#windows\b|Download for Windows/);
    expect(part(page, "windows")).toBeNull();
    expect(row(page, "Windows")).toHaveTextContent(/Coming\.\s*Tell me when/);
    expect(generateMetadata().description).not.toContain("Windows");
    expect(renderToStaticMarkup(await InstallPage({ searchParams: Promise.resolve({}) }))).not.toContain("on=windows");
    const soon = renderToStaticMarkup(await SoonPage({ params: Promise.resolve({ what: "vpn" }) }));
    expect(soon).not.toContain("Windows has it");
    expect(renderToStaticMarkup(<HelpPage />)).toContain("the list in the menu of a Mac. On Linux,");
    for (const text of [soon, renderToStaticMarkup(<TodayPage />), await llms().text()]) expect(text).toContain(`Go online from another country on ${pkg ? "" : "the Mac, "}Windows and Android too.`);
  });

  it("is on all of them once there is one, and nobody is told that it is coming", async () => {
    vi.stubEnv("IOGRID_MAC_VPN_DOWNLOAD_URL", PKG);
    vi.stubEnv("IOGRID_WINDOWS_VPN_DOWNLOAD_URL", MSI);
    const page = await open(MAC);
    expect(within(row(page, "Windows")).getByRole("link", { name: "Download for Windows" })).toHaveAttribute("href", MSI);
    expect(row(page, "Windows")).toHaveTextContent("Windows 10 or 11, with a processor of Intel or AMD.");
    expect(row(page, "Android")).toHaveTextContent("Coming.");
    expect(page).toHaveTextContent("use it on the iPhone, the Mac, Windows and Linux with one code.");
    expect(generateMetadata().description).toBe(
      "Go online from another country: on the iPhone by invitation, on the Mac and on Windows as a download, on Linux from our signed repository.",
    );

    const install = document.createElement("div");
    install.innerHTML = renderToStaticMarkup(await InstallPage({ searchParams: Promise.resolve({}) }));
    expect(within(install.querySelector<HTMLElement>("#win")!).getByRole("link", { name: /^There is a small package for that/ })).toHaveAttribute("href", "/vpn?on=windows#windows");
    const soon = await SoonPage({ params: Promise.resolve({ what: "vpn" }) });
    const soonMeta = await soonMetadata({ params: Promise.resolve({ what: "vpn" }) });
    const today = renderToStaticMarkup(<TodayPage />);
    expect(today).toContain("The VPN on your iPhone, Mac, Windows PC and Linux");
    expect(today).toContain("The VPN on a Mac, Windows and Linux is open for everybody, the rest is by invitation.");
    expect(renderToStaticMarkup(soon)).toContain('href="/vpn?on=windows#windows"');
    expect(renderToStaticMarkup(<HelpPage />)).toContain("the list in the menu of a Mac or a Windows PC. On Linux,");
    for (const text of [renderToStaticMarkup(soon), soonMeta.description!, today, await llms().text()]) {
      expect(text).toContain("Go online from another country on Android too.");
      expect(text).not.toContain("on Windows and Android");
    }
  });

  it("has its steps for whoever sits at a PC, before those of the Mac, and for the address that asks for them", async () => {
    vi.stubEnv("IOGRID_MAC_VPN_DOWNLOAD_URL", PKG);
    expect(part(await open(WINDOWS, { on: "windows" }), "windows")).toBeNull();
    cleanup();
    vi.stubEnv("IOGRID_WINDOWS_VPN_DOWNLOAD_URL", MSI);
    const steps = async (device: typeof MAC, on?: string) => {
      const page = await open(device, { on });
      const ids = [...page.querySelectorAll("section")].map((s) => s.id).filter((id) => ["linux", "windows", "mac"].includes(id));
      cleanup();
      return ids;
    };
    expect(await steps(WINDOWS)).toEqual(["windows", "mac"]);
    expect(await steps(IPHONE)).toEqual(["mac"]);
    expect(await steps(MAC, "windows")).toEqual(["windows", "mac"]);
    expect(await steps(LINUX)).toEqual(["linux", "mac"]);
  });

  it("goes to its steps after the click, and does not keep the file from coming", async () => {
    vi.stubEnv("IOGRID_WINDOWS_VPN_DOWNLOAD_URL", MSI);
    const page = await open(WINDOWS);
    const steps = part(page, "windows");
    steps.scrollIntoView = vi.fn();
    for (const link of within(page).getAllByRole("link", { name: "Download for Windows" })) {
      let kept = true;
      window.addEventListener("click", (e) => { kept = e.defaultPrevented; e.preventDefault(); }, { once: true });
      fireEvent.click(link);
      expect(kept).toBe(false);
      expect(within(steps).getByRole("heading", { level: 2 })).toHaveFocus();
    }
    expect(steps.scrollIntoView).toHaveBeenCalledTimes(2);
    expect([...steps.querySelectorAll("li b")].slice(0, 3).map((b) => b.textContent)).toEqual(["Open the file", "Press “Agree and install”", "Switch it on"]);
    expect(steps).toHaveTextContent(MSI.split("/").pop()!);
    // What only a package without a signature needs. They go when it has one.
    for (const words of ["choose “Keep”", "“Run anyway”", "“Unknown publisher”", "“Smart App Control”"]) expect(steps).toHaveTextContent(words);
  });
});

it("has the container only when its files are there, with the commands of the guide, which are the tested ones", async () => {
  expect(part(await open(), "containers")).toBeNull();
  cleanup();
  vi.stubEnv("IOGRID_VPN_CONTAINER_FOLDER_URL", "https://releases.iogrid.org/latest");
  const place = part(await open(), "containers");

  const guide = readFileSync(path.join(process.cwd(), "../installer/README.md"), "utf8");
  const [load, run] = [...guide.split("\n## The VPN as a container\n")[1].matchAll(/```bash\n([^]*?)\n```/g)].map((block) => block[1].replace(/ \\\n */g, " ").split("\n"));
  const codes = [...place.querySelectorAll(".codeb")].map((code) => code.textContent);
  expect(codes).toEqual([load.join(" && "), ...run]);
  for (const words of ["--network container:vpn --cap-drop NET_RAW", "network_mode: service:vpn", "docker exec vpn iogrid-vpn off", "docker exec vpn iogrid-vpn on gb"])
    expect(place).toHaveTextContent(words);
  for (const words of ["--network container:vpn --cap-drop NET_RAW", "docker exec vpn iogrid-vpn on gb"]) expect(guide).toContain(`\`${words}\``);
});

describe("the first button", () => {
  it.each([
    ["a Mac", MAC, "Download for Mac", PKG, "macOS 13 or later, with an Apple or an Intel chip."],
    ["an iPhone", IPHONE, "Ask for an invitation", "/ask?for=vpn", "For the iPhone, by invitation today."],
    ["an Android phone", ANDROID, "Download for Android", APK, "Android 10 or later."],
    ["Linux", LINUX, "Get it for Linux", "#linux", "For Debian, Ubuntu, Fedora, and Red Hat with its family."],
    ["Windows", WINDOWS, "See your device", "#devices", "For the Mac, Android and Linux, and for the iPhone by invitation."],
  ])("is that of %s, in the page that the server sends and after it", async (_, device, word, href, note) => {
    vi.stubEnv("IOGRID_MAC_VPN_DOWNLOAD_URL", PKG);
    vi.stubEnv("IOGRID_ANDROID_VPN_DOWNLOAD_URL", APK);
    for (const page of [await fromTheServer(device), await open(device)]) {
      expect(first(page)).toHaveTextContent(word);
      expect(first(page)).toHaveAttribute("href", href);
      expect(hero(page)).toHaveTextContent(note);
    }
  });

  it("is that of Windows once there is a package, and the line beside it names all three", async () => {
    vi.stubEnv("IOGRID_MAC_VPN_DOWNLOAD_URL", PKG);
    vi.stubEnv("IOGRID_WINDOWS_VPN_DOWNLOAD_URL", MSI);
    for (const page of [await fromTheServer(WINDOWS), await open(WINDOWS)]) {
      expect(first(page)).toHaveTextContent("Download for Windows");
      expect(first(page)).toHaveAttribute("href", MSI);
      expect(hero(page)).toHaveTextContent("Windows 10 or 11, with a processor of Intel or AMD.");
    }
    cleanup();
    expect(hero(await open(IPAD))).toHaveTextContent("For the Mac, Windows and Linux, and for the iPhone by invitation.");
  });

  it("gives no iPad a file for a Mac, though it says that it is one", async () => {
    vi.stubEnv("IOGRID_MAC_VPN_DOWNLOAD_URL", PKG);
    const page = await open(IPAD);
    await waitFor(() => expect(first(page)).toHaveTextContent("See your device"));
    expect(hero(page).innerHTML).not.toContain(".pkg");
  });

  it("leads a Mac to its line while there is no package", async () => {
    const page = await open(MAC);
    expect(first(page)).toHaveAttribute("href", "#devices");
    expect(hero(page)).toHaveTextContent("For Linux, and for the iPhone by invitation.");
    expect(part(page, "devices")).toBeInTheDocument();
  });

  // It says "X11; Linux" like a computer, but it has a touch screen and an ARM chip.
  it("gives no Android tablet a command for a computer", async () => {
    const page = await open({ userAgent: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/141.0", platform: "Linux aarch64", maxTouchPoints: 5 });
    await waitFor(() => expect(first(page)).toHaveTextContent("See your device"));
  });

  it("asks somebody who is signed in for no invitation: he has one, and asks for the app", async () => {
    asked.signedIn = true;
    const page = await open(IPHONE);
    expect(first(page)).toHaveTextContent("Ask for the app");
    expect(within(row(page, "iPhone")).getByRole("link", { name: "Ask for the app" })).toHaveAttribute("href", "/ask?for=vpn");
    expect(page).not.toHaveTextContent("Ask for an invitation");
  });
});

describe("the page", () => {
  it("has a line for each device, and one mail for each that is coming", async () => {
    const page = await open();
    const rows = within(part(page, "devices")).getAllByRole("listitem");
    expect(rows.map((li) => li.querySelector("b")!.textContent)).toEqual(["iPhone", "Mac", "Linux", "Windows", "Android"]);
    for (const li of rows) expect(li.querySelector(".os.dev svg")).toBeInTheDocument();
    expect(within(rows[2]!).getByRole("link", { name: /^See how/ })).toHaveAttribute("href", "/vpn?on=linux#linux");
    for (const li of [rows[1]!, ...rows.slice(3)]) expect(within(li).getByRole("link", { name: /^Tell me when the VPN opens for / })).toHaveAttribute("href", "/soon/vpn");
  });

  it("goes to the three steps after the click, and does not keep the file from coming", async () => {
    vi.stubEnv("IOGRID_MAC_VPN_DOWNLOAD_URL", PKG);
    const page = await open(MAC);
    const steps = part(page, "mac");
    const scrolled = vi.fn();
    steps.scrollIntoView = scrolled;
    for (const link of within(page).getAllByRole("link", { name: "Download for Mac" })) {
      // jsdom cannot load it; the handlers of the page come first.
      let kept = true;
      window.addEventListener("click", (e) => { kept = e.defaultPrevented; e.preventDefault(); }, { once: true });
      fireEvent.click(link);
      expect(kept).toBe(false);
      expect(within(steps).getByRole("heading", { level: 2 })).toHaveFocus();
    }
    expect(scrolled).toHaveBeenCalledTimes(2);
    expect([...steps.querySelectorAll("ol h3")].map((h) => h.textContent)).toEqual(["Open the file", "Press “Continue”", "Sign in"]);
  });

  it("speaks of the package as the package does", async () => {
    vi.stubEnv("IOGRID_MAC_VPN_DOWNLOAD_URL", PKG);
    vi.stubEnv("IOGRID_MAC_VPN_UPDATES_ITSELF", "true");
    const steps = part(await open(MAC), "mac");
    const itself = ["Welcome", "Conclusion"].map((name) => readFileSync(path.join(process.cwd(), `../installer/macos/vpn/Resources/${name}.html`), "utf8")).join("");
    for (const words of ["sign in", "“Uninstall ioGrid…” in its menu", "new versions come by themselves"]) {
      expect(itself.toLowerCase()).toContain(words.toLowerCase());
      expect(steps.textContent!.toLowerCase()).toContain(words.toLowerCase());
    }
    // What only the whole ioGrid does, and where it stands. Never a price.
    expect(steps).toHaveTextContent("Only what is open today stands there, and nothing is shared before your yes.");
    expect(within(steps).getByRole("link", { name: "Share your Mac" })).toHaveAttribute("href", "/providers");
    expect(steps).not.toHaveTextContent(/GRID\b(?!.*package)|\d\s?%/);
  });

  // The package for the Mac links to this place (https://iogrid.org/vpn#who-sees-what): the name is fixed.
  it.each(["", PKG])("says at #who-sees-what who sees what, with the setting %j", async (value) => {
    vi.stubEnv("IOGRID_MAC_VPN_DOWNLOAD_URL", value);
    const place = part(await open(), "who-sees-what");
    expect(within(place).getByRole("heading", { name: "Who sees what." })).toBeInTheDocument();
    for (const fact of [
      "It sees which servers you reach and from which address you come, as your internet provider does without a VPN.",
      "What you read and write on websites with a lock stays closed to it.",
      "Today they are ioGrid’s own, in data centers.",
      "each only after a yes of its owner",
      "It knows a number and no name, or your account if the device is signed in. It counts how much goes through, not what.",
    ]) expect(place).toHaveTextContent(fact);
  });

  it("says what holds: the free share, a paid month, a second stop, a hotel, and what the places are", async () => {
    const page = await open();
    for (const fact of [
      "2 GB a month are free On each of your devices.",
      "with a paid month or an account the VPN works there too.",
      "One paid month counts for five devices",
      "You buy it here or in the iPhone app, and use it on the iPhone and Linux with one code.",
      "Your VPN is already encrypted. This adds a second stop.",
      "Off by default.",
      "Sign in there first, then switch the VPN on.",
    ]) expect(page.textContent!.replace(/free(?=On)/, "free ")).toContain(fact);
    expect(within(page).getByRole("link", { name: "Buy a month" })).toHaveAttribute("href", "/balance/vpn");
    expect(part(page, "places")).toHaveTextContent("Each of these places is a data center today, and the computers in it are ioGrid’s own.");
  });
});

it("the terms know the VPN, and lead to who sees what", () => {
  const { container } = render(<TermsPage />);
  const vpn = screen.getByText("C6. The VPN").parentElement!;
  expect(vpn).toHaveTextContent("2 GB a month are free for each device. A paid month comes out of your balance and does not renew itself.");
  expect(vpn).toHaveTextContent("It costs 60 GRID and is for five devices at the same time, for 30 days from when the first of them uses its code.");
  expect(vpn).toHaveTextContent("The Acceptable Use Policy below holds for the VPN too.");
  expect(within(vpn).getByRole("link", { name: "who sees what" })).toHaveAttribute("href", "/vpn#who-sees-what");
  expect(container).toHaveTextContent("Last updated 2027-01-01.");
});

// The same switch as in vpn-svc (docs/adr/0033): none of them promises a home, and none forgets it once there are some.
it.each([
  ["", /Later there are also homes of people/, /If you choose a home|also has homes/],
  ["on", /A home belongs|if you choose a home/i, /data center today|Today they are|Later there are/],
])("say whose the computers are, with VPN_HOMES %j", async (homes, says, never) => {
  vi.stubEnv("VPN_HOMES", homes);
  const texts = [
    (await open()).textContent,
    render(<PrivacyPage />).container.textContent,
    render(<EulaPage />).container.textContent,
    render(<AppPrivacyPage />).container.textContent,
  ];
  for (const text of texts) {
    expect(text).toMatch(says);
    expect(text).not.toMatch(never);
  }
});

it("the privacy notice has the same facts, and says who looks up the names", () => {
  const { container } = render(<PrivacyPage />);
  for (const fact of [
    "For the VPN you are a number and no name to us. Of a device that is signed in we know the account. We count how much goes through, not what.",
    "How much of your balance a signed-in device has used on a day is kept like every payment.",
    "If you got GRID to try the VPN, such a fingerprint stays with the payments, because each mailbox gets them once.",
    "one of our own in a data center today",
    "sees which servers you reach and from which address you come, as your internet provider does without a VPN.",
    "with the address of the computer that you go out through, and not with yours.",
  ]) expect(container).toHaveTextContent(fact);
});

it.each([
  ["", false, false],
  [PKG, false, true],
  [PKG, true, false],
])("with the package %j and a program that uses a month: %j, it says that a Mac cannot use it yet: %j", async (value, uses, says) => {
  vi.stubEnv("IOGRID_MAC_VPN_DOWNLOAD_URL", value);
  macUses.month = uses;
  const page = await open();
  expect(page.textContent!.includes("A Mac cannot use it yet.")).toBe(says);
  expect(page.textContent!.includes("use it on the iPhone, the Mac and Linux with one code.")).toBe(uses);
  expect(page).not.toHaveTextContent("I have a month on another device");
});

it("says nowhere that only the iPhone app sells a month", () => {
  const src = path.join(process.cwd(), "src");
  const files = readdirSync(src, { recursive: true, encoding: "utf8" }).filter((f) => /\.tsx?$/.test(f) && !f.startsWith("test"));
  expect(files.length).toBeGreaterThan(100);
  for (const f of files) expect(readFileSync(path.join(src, f), "utf8"), f).not.toContain("You buy it in the iPhone app");
});
