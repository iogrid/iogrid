import { homeOf, type Ask } from "@/lib/home/answer";

/** As the server of the website does it: /api/home is put together from the calls that a test answers. */
export const withHome = (get: (path: string) => unknown) => async (path: string) => {
  if (!path.startsWith("/api/home?")) return get(path);
  const asked = new URLSearchParams(path.split("?")[1]);
  return homeOf((async (one: string) => get(one)) as Ask, asked.get("workspace_id") ?? "", asked.get("person") ?? undefined);
};
