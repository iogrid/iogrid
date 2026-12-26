/** So many letters a link has at most, and so many it has as a message, in which a quote counts twice (docs/contracts/demo-v1). */
const LETTERS = 2048;
const AS_A_MESSAGE = 3900;

/** Why this is no link for the app, in words for whoever has typed it, or nothing. Which links the app has only the phone knows. */
export function notALink(link: string): string | undefined {
  if (link === "") return "Please put in a link first.";
  if (/^https?:/i.test(link)) return "This is the address of a web page. Only links of the app itself work here, such as example://connect.";
  if (!/^[a-z][a-z0-9+.-]*:/i.test(link)) return "A link of an app begins with its own word and a colon, such as example://connect.";
  if (/[^!-~]/.test(link)) return "A link has no spaces, and only letters from A to Z, digits and signs. Others are written as %20 or %C3%A9.";
  if (link.length > LETTERS || JSON.stringify(link).length > AS_A_MESSAGE) return "This link is too long. It may have 2,048 letters.";
}
