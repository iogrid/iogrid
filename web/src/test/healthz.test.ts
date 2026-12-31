import { afterEach, expect, it, vi } from "vitest";
import { GET } from "@/app/healthz/route";

afterEach(() => vi.unstubAllEnvs());

it("says that the website is up, and which commit it is from", async () => {
  vi.stubEnv("IOGRID_COMMIT", "0123456789abcdef0123456789abcdef01234567");
  const answer = GET();
  expect(answer.status).toBe(200);
  expect(await answer.text()).toBe("ok");
  expect(answer.headers.get("x-iogrid-commit")).toBe("0123456789abcdef0123456789abcdef01234567");
});

it("is up too when nobody has told it its commit", async () => {
  vi.stubEnv("IOGRID_COMMIT", "");
  const answer = GET();
  expect(await answer.text()).toBe("ok");
  expect(answer.headers.has("x-iogrid-commit")).toBe(false);
});
