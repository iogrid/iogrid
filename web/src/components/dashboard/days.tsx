/** What was used on each day, the newest first: a line each, so that it is read on a mobile and by a screen reader too. */
export function Days({ days, format }: { days: { day: string; amount: number }[]; format(amount: number): string }) {
  const most = Math.max(...days.map((d) => d.amount), 1);
  return (
    <section aria-labelledby="days" className="rounded-md border border-border bg-card p-4">
      <h2 id="days" className="text-sm font-semibold">
        Each day
      </h2>
      <ol className="mt-3 space-y-2 text-sm">
        {days.map(({ day, amount }) => (
          <li key={day} className="grid grid-cols-[4rem_1fr_5.5rem] items-center gap-3">
            <time dateTime={day} className="text-muted-foreground">
              {new Date(day).toLocaleDateString(undefined, { day: "numeric", month: "short", timeZone: "UTC" })}
            </time>
            <span aria-hidden="true" className="h-3 min-w-0.5 rounded-sm bg-primary" style={{ width: `${(amount / most) * 100}%` }} />
            <span className="text-right tabular-nums">{format(amount)}</span>
          </li>
        ))}
      </ol>
    </section>
  );
}
