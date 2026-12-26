/** So many letters a link has at most, and so many it has as a message, in which a quote counts twice (docs/contracts/demo-v1). */
const LETTERS = 2048;
const AS_A_MESSAGE = 3900;

const PAGE = /^https?:/i;
/** "example.org", "www.example.org:8080/a?b": as people write an address. "com.example.shop:/a" is a link of an app. */
const WITHOUT_ITS_BEGINNING = /^[^\s/?#:@.]+(\.[^\s/?#:@.]+)+(:\d{1,5})?([/?#].*)?$/;

function address(typed: string): string | undefined {
  try {
    return new URL(typed).href;
  } catch {
    return undefined;
  }
}

/** What he has typed, as it goes to a phone that opens web pages too: as the browser of this page would write that address. */
export const forItsBrowser = (typed: string): string =>
  (PAGE.test(typed) ? address(typed) : WITHOUT_ITS_BEGINNING.test(typed) ? address(`https://${typed}`) : undefined) ?? typed;

/**
 * Why this is no link for the phone, in words for whoever has typed it, or nothing. Which links the apps have only the phone knows.
 * `pages`: it opens web pages too.
 */
export function notALink(link: string, pages = false): string | undefined {
  if (link === "") return "Please put in a link first.";
  if (PAGE.test(link)) {
    if (!pages) return "This is the address of a web page. Only links of the app itself work here, such as example://connect.";
    if (!address(link)) return "This address is not complete. It looks like this: https://example.org";
  } else if (!/^[a-z][a-z0-9+.-]*:/i.test(link)) {
    return pages
      ? "This is no address and no link. An address looks like example.org, and a link of an app like example://connect."
      : "A link of an app begins with its own word and a colon, such as example://connect.";
  }
  if (/[^!-~]/.test(link)) return "A link has no spaces, and only letters from A to Z, digits and signs. Others are written as %20 or %C3%A9.";
  if (link.length > LETTERS || JSON.stringify(link).length > AS_A_MESSAGE) return "This link is too long. It may have 2,048 letters.";
}
