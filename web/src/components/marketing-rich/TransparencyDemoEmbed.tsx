// A drawing of the audit page of a provider. Nothing in it is real, and it says so.

const exampleEvents = [
  {
    category: "E-commerce price monitoring",
    target: "shop.example",
    customer: "Customer A",
    size: "4.2 MB",
  },
  {
    category: "SEO rank check",
    target: "search.example",
    customer: "Customer B",
    size: "0.8 MB",
  },
  {
    category: "Ad verification",
    target: "news.example",
    customer: "Customer C",
    size: "1.1 MB",
  },
  {
    category: "AI training data",
    target: "library.example",
    customer: "Customer D",
    size: "2.6 MB",
  },
];

export function TransparencyDemoEmbed() {
  return (
    <figure className="rounded-xl border border-neutral-200 bg-white p-5 shadow-md">
      <figcaption className="mb-3 text-xs text-neutral-700">
        <span className="font-semibold">Example.</span> This is how the audit
        page of a provider looks. It shows no real traffic.
      </figcaption>
      <ul className="space-y-2 font-mono text-xs">
        {exampleEvents.map((e) => (
          <li
            key={e.target}
            className="rounded-md border border-neutral-100 bg-neutral-50 p-3"
          >
            <span className="font-semibold text-primary-700">{e.category}</span>
            <div className="mt-1 flex items-center justify-between text-neutral-700">
              <span>
                &rarr; <span className="text-neutral-900">{e.target}</span>
              </span>
              <span className="font-tabular">{e.size}</span>
            </div>
            <div className="mt-1 text-neutral-600">{e.customer}</div>
          </li>
        ))}
      </ul>
    </figure>
  );
}
