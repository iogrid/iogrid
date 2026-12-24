import * as React from "react";

/**
 * The part of the page that had the focus is gone when this one comes. So the focus goes to
 * its heading, and a screen reader reads it.
 */
export function FocusedHeading({ children, className }: { children: React.ReactNode; className?: string }) {
  const ref = React.useRef<HTMLHeadingElement>(null);
  React.useEffect(() => ref.current?.focus({ preventScroll: true }), []);
  return (
    <h1 ref={ref} tabIndex={-1} className={`outline-none ${className ?? ""}`}>
      {children}
    </h1>
  );
}
