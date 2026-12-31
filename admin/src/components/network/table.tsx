import * as React from "react";

/** A table that a mobile moves sideways inside its own frame. `ends`: how many columns at the right hold numbers. */
export const Table = ({ label, heads, ends = 0, children }: { label: string; heads: string[]; ends?: number; children: React.ReactNode }) => (
  <div className="tblbox" tabIndex={0} role="region" aria-label={label}>
    <table className="tbl">
      <thead>
        <tr>
          {heads.map((head, i) => (
            <th key={head} scope="col" className={i >= heads.length - ends ? "n" : undefined} style={i ? undefined : { whiteSpace: "normal" }}>
              {head}
            </th>
          ))}
        </tr>
      </thead>
      <tbody>{children}</tbody>
    </table>
  </div>
);
