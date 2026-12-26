/** The two marks of ioGrid: a bar is what comes in, a ring is what goes out. A word always stands beside them. */

export const In = () => <i className="i" aria-hidden="true" />;
export const Out = () => <i className="o" aria-hidden="true" />;

export const Logo = () => (
  <svg viewBox="0 0 31 23" fill="none" aria-hidden="true">
    <circle cx="3.5" cy="3.5" r="3.5" fill="currentColor" />
    <rect y="8.5" width="7" height="14.5" rx="3.5" fill="currentColor" />
    <circle cx="20" cy="14" r="6" stroke="currentColor" strokeWidth="6" />
  </svg>
);

/** The ring that closes once a minute: something of mine is open. */
export const Ring = () => (
  <svg className="ringwrap" viewBox="0 0 22 22" aria-hidden="true" fill="none" stroke="currentColor" strokeWidth="4.5">
    <circle cx="11" cy="11" r="8" strokeOpacity=".34" />
    <circle className="fill" cx="11" cy="11" r="8" pathLength="100" strokeDasharray="100" transform="rotate(-90 11 11)" />
  </svg>
);

/** The bar that fills once a minute: a Mac earns. */
export const Stick = () => (
  <svg className="ringwrap" viewBox="0 0 22 22" aria-hidden="true" fill="currentColor">
    <rect x="7.5" width="7" height="22" rx="3.5" opacity=".34" />
    <rect className="fill" x="7.5" width="7" height="22" rx="3.5" />
  </svg>
);
