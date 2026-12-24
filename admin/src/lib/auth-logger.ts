/**
 * What NextAuth writes to the log when something fails; web/ and admin/ have the
 * same copy. Its own logger prints all that an error carries along: the claims of
 * a refused ID token, an answer of the issuer with the tokens in it, the values
 * of a database query. This one prints what went wrong, never what was in it.
 */
export const authLogger = {
  error(error: Error) {
    const cause = behind(error);
    const codes: unknown[] = [];
    for (let e: Error | undefined = error; e; e = behind(e)) {
      // `error` is the word of OAuth for what the issuer did not like, for
      // example invalid_client.
      const { code, error: word } = e as { code?: unknown; error?: unknown };
      codes.push(code, word);
      // Only the kind of what lies deeper: its message may quote an answer.
      if (e !== error && e !== cause) codes.push(e.name);
    }
    console.error(
      `[auth][error] ${(error as { type?: string }).type ?? error.name}:`,
      [message(error), cause && message(cause)].filter(Boolean).join(": "),
      codes.filter((c) => typeof c === "string" && /^\w{1,50}$/.test(c)).join(" "),
    );
  },
  /**
   * The only place where NextAuth says with which word the issuer has sent a
   * person back, for example invalid_scope: its error does not carry it. What
   * else comes here, tokens among it, is not printed.
   */
  debug(what: string, details?: unknown) {
    const word = (details as { error?: unknown } | undefined)?.error;
    if (what === "OAuthCallbackError" && typeof word === "string" && /^\w{1,50}$/.test(word)) {
      console.error(`[auth][error] ${what}: the issuer says ${word}`);
    }
  },
};

/** NextAuth keeps the error of somebody else in `cause.err`. */
function behind({ cause }: Error): Error | undefined {
  if (cause instanceof Error) return cause;
  const { err } = (cause ?? {}) as { err?: unknown };
  return err instanceof Error ? err : undefined;
}

/**
 * The first line, because the values of a query stand on the next one, and no
 * address. Nothing of a SyntaxError: it quotes the answer that is not JSON.
 */
function message(error: Error): string {
  if (error instanceof SyntaxError) return error.name;
  return error.message.replace(/\n.*/s, "").replace(/[^\s<>"'@]+@[^\s<>"'@]+/g, "…@…");
}
