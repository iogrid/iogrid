import * as React from "react";

/**
 * The title of the tab, for as long as the caller is on the page. The framework writes the page's
 * own title into the document when it wakes that part up, and that can be after our own code: so
 * whatever replaces our title is replaced again. It is a layout effect because its end must come
 * in the same step as the next page's title, or that one would be replaced too.
 *
 * Only one at a time may say it: two would replace each other's words without an end. Without words it says nothing.
 */
export function useTitle(words: string | undefined): void {
  React.useLayoutEffect(() => {
    if (words === undefined) return;
    const title = `${words} — iogrid`;
    const set = () => {
      // Not `document.title`: that one reads two spaces as one, and an app's name can have two. It would never be equal.
      if (document.head.querySelector("title")?.textContent !== title) document.title = title;
    };
    set();
    const replaced = new MutationObserver(set);
    replaced.observe(document.head, { childList: true, subtree: true, characterData: true });
    return () => replaced.disconnect();
  }, [words]);
}
