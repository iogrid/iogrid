/**
 * The mail server of the sign-in links, for nodemailer. web/ and admin/ have
 * the same copy.
 *
 * Without EMAIL_SERVER_USER there is no login: a server that offers one refuses
 * an empty one. A login never travels unencrypted: without TLS from the start
 * (port 465) the server has to offer STARTTLS, or no mail is sent.
 */
export function mailServer() {
  const user = process.env.EMAIL_SERVER_USER;
  return {
    host: process.env.EMAIL_SERVER_HOST,
    port: Number(process.env.EMAIL_SERVER_PORT || 587),
    requireTLS: !!user,
    // NextAuth fills in an empty login when there is no `auth`; null stays.
    auth: user
      ? { user, pass: process.env.EMAIL_SERVER_PASSWORD }
      : (null as unknown as undefined),
  };
}
