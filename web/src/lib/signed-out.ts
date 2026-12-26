/**
 * Somebody has signed out in another tab, or his session is over. He signs in again and comes back to the
 * same place. The sign-in says that nothing is lost (`out`): a page with "0" would say the opposite.
 */
export function signedOut(): void {
  const here = window.location.pathname + window.location.search;
  window.location.assign(`/account?${new URLSearchParams({ callbackUrl: here, error: "SignedOut" })}`);
}
