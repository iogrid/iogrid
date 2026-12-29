import type { Sql } from "postgres";

/**
 * What this server does beside answering, from its start on: nothing. The website has a file of the
 * same name, which forgets people whose accounts are gone. Here are only operators, and they need no
 * account.
 */
export const onStart: (newClient: () => Sql) => void = () => {};
