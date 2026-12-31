import * as React from "react";

import { duration } from "./network";
import { Table } from "./table";

export const number = (n: number) => n.toLocaleString("en-US");
/** "93 (98 %)". One that failed is never 100 % of the others. What has a goal is rounded down: 94.9 % is not yet 95 %. */
export const share = (n: number, all: number, round = Math.round) => (all ? `${number(n)} (${n === all ? 100 : Math.min(99, round((n / all) * 100))} %)` : number(n));
export const within = (seconds?: number) => (seconds === undefined ? <span className="soft">not known</span> : duration(Math.max(1, Math.round(seconds))));
export const ms = (value?: number) => (value === undefined ? undefined : value / 1000);
export const spanName = (hours: number) => (hours === 24 ? "24 hours" : `${hours / 24} days`);
export const dayName = (day: string) => new Date(`${day}T00:00:00Z`).toLocaleDateString("en-GB", { timeZone: "UTC", day: "numeric", month: "short" });

export type Line = [name: string, values: React.ReactNode[]];

/** One line for each number, one column for each span of time. */
export const Numbers = ({ about, columns, lines }: { about: string; columns: string[]; lines: Line[] }) => (
  <Table label={about} heads={[about, ...columns]} ends={columns.length}>
    {lines.map(([name, values]) => (
      <tr key={name}>
        <th scope="row" style={{ fontWeight: 400 }}>{name}</th>
        {values.map((value, i) => <td key={columns[i]} className="n">{value}</td>)}
      </tr>
    ))}
  </Table>
);
