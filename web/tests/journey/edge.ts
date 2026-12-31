/**
 * The public door of the API: which service gets a call to api.iogrid.org, as the rules in
 * infra/k8s/traefik/ingressroutes.yaml say. What is not published there answers nobody.
 */
import { readFileSync } from "node:fs";
import path from "node:path";

const HOST = "api.iogrid.org";

const rules = readFileSync(path.resolve(__dirname, "../../../infra/k8s/traefik/ingressroutes.yaml"), "utf8")
  .split(/^ {2}- kind: Rule$/m)
  .slice(1)
  .map((block) => {
    const [, folded, line] = /^ {4}match: (?:>-\n((?: {6}.*\n)+)|(.*)\n)/m.exec(block) ?? [];
    const priority = /^ {4}priority: (\d+)$/m.exec(block)?.[1];
    const service = /^ {4}services:\n {4}- name: (\S+)$/m.exec(block)?.[1];
    return { match: folded ?? line ?? "", priority: Number(priority), service };
  })
  .filter((rule) => rule.match.includes(`\`${HOST}\``));

/** The name of the service, or undefined: no rule lets this call in. */
export function published(method: string, url: string) {
  const at = url.split("?")[0]!;
  const [first] = rules.filter((rule) => holds(rule.match, method, at)).sort((a, b) => b.priority - a.priority);
  if (first && !(first.service && first.priority)) throw new Error(`cannot read this rule: ${first.match}`);
  return first?.service;
}

function holds(match: string, method: string, at: string) {
  const is: Record<string, (value: string) => boolean> = {
    Host: (value) => value === HOST,
    Method: (value) => value === method,
    Path: (value) => value === at,
    PathRegexp: (value) => new RegExp(value).test(at),
  };
  let rest = match.replace(/(\w+)\(`([^`]*)`\)/g, (all, what: string, value: string) => String(is[what]?.(value) ?? all));
  if (/[^\s()&|a-z]/.test(rest)) throw new Error(`cannot read this rule: ${match}`);
  while (rest.includes("(")) rest = rest.replace(/\(([^()]*)\)/g, (_, inner: string) => String(any(inner)));
  return any(rest);
}

const any = (words: string) => words.split("||").some((part) => part.split("&&").every((word) => word.trim() === "true"));
