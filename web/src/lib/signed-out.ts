import { door } from "@/lib/door";

/**
 * Somebody has signed out in another tab, or his session is over. He signs in again and comes back to the
 * same place. The door says that nothing is lost (`SignedOut`): a page with "0" would say the opposite.
 */
export function signedOut(): void {
  const here = window.location.pathname + window.location.search;
  window.location.assign(door(here, "SignedOut"));
}
