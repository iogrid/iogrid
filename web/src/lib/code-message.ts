import type { CodeProblem } from "@/lib/sign-in-code";

/**
 * What the sign-in page says when a step with a code did not work. No sentence depends
 * on who the address belongs to; only "refused" does, for somebody who has proven it.
 * While the website is closed there are ready links, for whom no code comes.
 */
export function codeMessage(problem: CodeProblem | "refused" | "fault", closed = false): string {
  switch (problem) {
    case "address":
      return "Please check the address: this is not one email address.";
    case "digits":
      return "The code has six digits. Please type it as it stands in the mail.";
    case "many":
      return `Too many codes were asked for, so we have not sent another one. Please try again in an hour${closed ? ", or ask us for a ready link" : ""}. If you have a code that is less than 10 minutes old, it still works.`;
    case "away":
      return "This does not work just now. Please try again in a minute.";
    case "wrong":
      return "This is not the code. Please use the one in the newest mail.";
    case "old":
      return "This code was already used or is too old. Please ask for a new one.";
    case "tries":
      return "Too many wrong tries: this code is no longer good. Please ask for a new one.";
    case "refused":
      return "We cannot sign you in with this address. Use the address of your invitation, or another way to sign in.";
    case "fault":
      return "The sign-in did not work. Please ask for a new code.";
  }
}
