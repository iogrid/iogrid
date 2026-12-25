// @vitest-environment node
import { renderToString } from "react-dom/server";
import { expect, it } from "vitest";

import { Demo } from "@/app/demo/demo";

// Our server knows no window, no finger and no memory of a browser. If drawing the page asks for
// one, the visitor gets an error of our server, and only his browser makes the page out of it.
it.each([
  ["the page", false, "Try an app"],
  ["the window of the phone", true, "is starting</h1>"],
])("our server draws %s", (_what, own, title) => {
  expect(typeof window).toBe("undefined");
  expect(renderToString(<Demo buildUrl="https://build.example" own={own} />)).toContain(title);
});
