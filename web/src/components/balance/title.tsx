"use client";

import * as React from "react";

/** With another step comes another heading, and whoever hears the page goes on there. */
export function Title({ children }: { children: string }) {
  const ref = React.useRef<HTMLHeadingElement>(null);
  const before = React.useRef(children);
  React.useEffect(() => {
    if (before.current !== children) ref.current?.focus();
    before.current = children;
  }, [children]);
  return (
    <h1 ref={ref} tabIndex={-1} className="outline-none">
      {children}
    </h1>
  );
}
