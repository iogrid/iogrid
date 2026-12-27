import * as React from "react";

/**
 * What one can do with an open phone, as signs. Our own drawings, all in one style: 24 by 24, one line of the same
 * thickness with round ends, in the colour of the text. A word always stands beside or below a sign, so they are hidden
 * from a screen reader.
 */

export type Icon = () => React.ReactElement;

const sign = (children: React.ReactNode, width = 1.8): Icon =>
  function Sign() {
    return (
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={width} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        {children}
      </svg>
    );
  };

/** Three times the same dot, or one of many. */
const dot = (x: number, y: number, r = 1.05) => <circle key={`${x} ${y}`} cx={x} cy={y} r={r} fill="currentColor" stroke="none" />;

export const HomeSign = sign(<path d="M3.6 11.4 12 4.2l8.4 7.2M6 9.6v8.2a2 2 0 0 0 2 2h8a2 2 0 0 0 2-2V9.6M10 19.6v-4.2a2 2 0 0 1 4 0v4.2" />);

export const BackSign = sign(<path d="M19.6 12H4.8M10.8 5.8 4.6 12l6.2 6.2" />);

/** An upright phone, and the way on which it is turned. */
export const TurnSign = sign(
  <>
    <rect x="2.6" y="6.4" width="9.6" height="15" rx="2.5" />
    <path d="M6.5 18.6h1.8M12.4 2.9c4.7.1 7.9 3.3 7.9 8M17.4 8.4l2.9 2.8 2.6-3" />
  </>,
);

export const KeyboardSign = sign(
  <>
    <rect x="2.4" y="5.8" width="19.2" height="12.4" rx="2.8" />
    <path d="M8.6 14.8h6.8" />
    {[6.2, 10.1, 13.9, 17.8].map((x) => dot(x, 9.2))}
    {[6.2, 10.1, 13.9, 17.8].map((x) => dot(x, 11.9))}
  </>,
);

/** What was copied goes down into it. */
export const PasteSign = sign(
  <>
    <path d="M8.6 5H7.2A2.2 2.2 0 0 0 5 7.2v11.2a2.2 2.2 0 0 0 2.2 2.2h9.6a2.2 2.2 0 0 0 2.2-2.2V7.2A2.2 2.2 0 0 0 16.8 5h-1.4" />
    <rect x="8.6" y="3.2" width="6.8" height="3.6" rx="1.4" />
    <path d="M12 10.2v6.4M9.2 13.9l2.8 2.8 2.8-2.8" />
  </>,
);

export const LinkSign = sign(
  <g transform="rotate(-45 12 12)">
    <path d="M10.2 8.2H7a3.8 3.8 0 0 0 0 7.6h3.2M13.8 8.2H17a3.8 3.8 0 0 1 0 7.6h-3.2M8.8 12h6.4" />
  </g>,
);

export const AddSign = sign(
  <>
    <rect x="3.8" y="3.8" width="16.4" height="16.4" rx="4.8" />
    <path d="M12 8.2v7.6M8.2 12h7.6" />
  </>,
);

export const FullSign = sign(<path d="M4.4 9V6.6a2.2 2.2 0 0 1 2.2-2.2H9M15 4.4h2.4a2.2 2.2 0 0 1 2.2 2.2V9M19.6 15v2.4a2.2 2.2 0 0 1-2.2 2.2H15M9 19.6H6.6a2.2 2.2 0 0 1-2.2-2.2V15" />);

export const RestartSign = sign(<path d="M19.4 12.6A7.4 7.4 0 1 1 17 6.6l2.6 2.2M19.8 4.2v4.6h-4.6" />);

export const MoreSign = sign([5.6, 12, 18.4].map((x) => dot(x, 12, 1.75)));

/** Two fingers that go apart. */
export const FingersSign = sign(
  <>
    <circle cx="8.9" cy="15.1" r="2.5" />
    <circle cx="15.1" cy="8.9" r="2.5" />
    <path d="M3.8 16.4v3.8h3.8M20.2 7.6V3.8h-3.8M4 20l2.4-2.4M20 4l-2.4 2.4" />
  </>,
);

/** The four keys with arrows. */
export const KeysSign = sign(
  <>
    <rect x="8.9" y="4.6" width="6.2" height="6.2" rx="1.7" />
    <rect x="1.7" y="12.6" width="6.2" height="6.2" rx="1.7" />
    <rect x="8.9" y="12.6" width="6.2" height="6.2" rx="1.7" />
    <rect x="16.1" y="12.6" width="6.2" height="6.2" rx="1.7" />
  </>,
);

/** The round button on the picture, and where it can go. */
export const MoveSign = sign(
  <>
    <circle cx="12" cy="12" r="3.3" />
    <path d="M9.8 4.9 12 2.7l2.2 2.2M9.8 19.1l2.2 2.2 2.2-2.2M4.9 9.8 2.7 12l2.2 2.2M19.1 9.8l2.2 2.2-2.2 2.2" />
  </>,
);

export const PauseSign = sign(<path d="M8.6 6v12M15.4 6v12" />, 3.2);

export const EndSign = sign(<path d="M12 3.6v8M7.2 6.7a7.6 7.6 0 1 0 9.6 0" />, 2.2);

export const CrossSign = sign(<path d="M6 6l12 12M18 6 6 18" />, 2.2);

/** The five services, and a plus. */
export const PhonesSign = sign(
  <>
    <rect x="6.4" y="2.4" width="11.2" height="19.2" rx="3" />
    <path d="M10.6 18.2h2.8" />
  </>,
  2,
);

export const BuildsSign = sign(
  <>
    <path d="M14.2 9.8L5.3 18.7a1.9 1.9 0 0 0 2.7 2.7l8.9-8.9" />
    <path d="M11.3 6.9l3.5-3.5 6.2 6.2-3.5 3.5c-.6.6-1.5.6-2.1 0l-4.1-4.1c-.6-.6-.6-1.5 0-2.1z" />
  </>,
  2,
);

export const ComputersSign = sign(
  <>
    <rect x="2.6" y="3.6" width="18.8" height="13.2" rx="2.6" />
    <path d="M8.4 20.6h7.2" />
    <path d="M10.2 7.4l5 2.3-2.2.8-.8 2.2z" fill="currentColor" strokeWidth="1.4" />
  </>,
  2,
);

export const ModelsSign = sign(
  <>
    <rect x="5.8" y="5.8" width="12.4" height="12.4" rx="2.6" />
    <circle cx="12" cy="12" r="2.4" />
    <path d="M9.3 2.6v3.2M14.7 2.6v3.2M9.3 18.2v3.2M14.7 18.2v3.2M2.6 9.3h3.2M2.6 14.7h3.2M18.2 9.3h3.2M18.2 14.7h3.2" />
  </>,
  2,
);

export const VpnSign = sign(
  <>
    <path d="M3 11.4L12 3.6l9 7.8" />
    <path d="M5.6 9.8v10.6h12.8V9.8" />
    <circle cx="12" cy="14.4" r="2.5" />
  </>,
  2,
);

export const PlusSign = sign(<path d="M12 5v14M5 12h14" />, 2.4);
