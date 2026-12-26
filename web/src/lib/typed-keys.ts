import { LARGEST_FILE, NOT_THE_FILE } from "@/lib/apple-file";
import { appleSecret } from "@/lib/google-apple";
import { appleKey, type Typed } from "@/lib/sign-in-keys";

/*
 * What somebody has typed in at /account/sign-in-keys, or one sentence that says what is wrong
 * with it. The sentence never repeats what he has typed.
 */

const said = (form: FormData, name: string) => String(form.get(name) ?? "").trim();

/** What Google shows about a client for a website: "Client ID" and "Client secret". */
export function readGoogle(form: FormData): Typed["google"] | string {
  const clientId = said(form, "client-id");
  const clientSecret = said(form, "client-secret");
  if (!/^[\w-]+\.apps\.googleusercontent\.com$/.test(clientId)) {
    return "This is not the Client ID. It ends in .apps.googleusercontent.com. Copy it from Google again.";
  }
  if (!/^[\w-]{16,200}$/.test(clientSecret)) {
    return "This is not the whole Client secret. It has only letters, digits, - and _, and no stars or spaces. Copy it from Google again.";
  }
  return { clientId, clientSecret };
}

const TEN = /^[A-Z0-9]{10}$/;

/** The file of a key for "Sign in with Apple", and the three names that belong to it. */
export async function readApple(form: FormData): Promise<Typed["apple"] | string> {
  const file = form.get("file");
  if (!(file instanceof File) || !file.name) {
    return "Choose the file from Apple. Its name begins with AuthKey_ and ends in .p8.";
  }
  const key = file.size <= LARGEST_FILE ? appleKey(await file.text()) : undefined;
  if (!key) return NOT_THE_FILE;
  const clientId = said(form, "services-id");
  const keyId = said(form, "key-id").toUpperCase();
  const teamId = said(form, "team-id").toUpperCase();
  if (!/^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$/.test(clientId)) {
    return "This is not the Services ID. It has dots in it and no spaces, as the address of a website has.";
  }
  if (!TEN.test(keyId)) {
    return "The Key ID has ten letters and digits. They are in the name of the file, after AuthKey_.";
  }
  if (!TEN.test(teamId)) {
    return "The Team ID has ten letters and digits. Apple shows it under Membership details.";
  }
  const named = /^AuthKey_([A-Z0-9]{10})/.exec(file.name)?.[1];
  if (named && named !== keyId) {
    return "The Key ID is not the one of this file. It is in the name of the file, after AuthKey_.";
  }
  if (teamId === keyId) {
    return "The Key ID and the Team ID are the same. Apple shows the Team ID under Membership details.";
  }
  await appleSecret({ clientId, teamId, keyId, key }); // it signs, as it has to for Apple
  return { clientId, teamId, keyId, pem: key.export({ type: "pkcs8", format: "pem" }).toString() };
}
