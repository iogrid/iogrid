import { cn } from "@/lib/utils";

/*
 * The two buttons as their owners want them, and not in our colours: same size, both easy to
 * see, light and dark. Change nothing here without a look at their pages:
 *   https://developers.google.com/identity/branding-guidelines
 *   https://developer.apple.com/design/human-interface-guidelines/sign-in-with-apple
 */
const shape =
  "flex h-11 w-full cursor-pointer items-center justify-center whitespace-nowrap rounded-md border font-medium focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background";

/** The colours, the 14 px of the text and the 12 and 10 px around the logo are Google's. */
export function GoogleButton() {
  return (
    <button
      type="submit"
      className={cn(
        shape,
        "gap-[10px] border-[#747775] bg-white px-3 font-['Google_Sans',Roboto,Arial,sans-serif] text-sm text-[#1f1f1f] dark:border-[#8e918f] dark:bg-[#131314] dark:text-[#e3e3e3]",
      )}
    >
      {/* Their logo, made from the SVG in their own bundle. It keeps its colours on both. */}
      {/* eslint-disable-next-line @next/next/no-img-element */}
      <img src="/google-g.png" alt="" width={20} height={20} />
      Continue with Google
    </button>
  );
}

/** Black on light, white on dark; the logo is as high as the button, the text 43 % of it. */
export function AppleButton() {
  return (
    <button
      type="submit"
      className={cn(
        shape,
        "border-black bg-black pr-[8%] pl-[4%] font-[-apple-system,system-ui,sans-serif] text-[19px] text-white dark:border-white dark:bg-white dark:text-black",
      )}
    >
      {/* Their logo for a button of 44 px, with the room around it that belongs to it. */}
      <svg aria-hidden="true" width="31" height="44" viewBox="0 0 31 44" fill="currentColor" className="-my-px shrink-0">
        <path d="M15.7099491,14.8846154 C16.5675461,14.8846154 17.642562,14.3048315 18.28274,13.5317864 C18.8625238,12.8312142 19.2852829,11.852829 19.2852829,10.8744437 C19.2852829,10.7415766 19.2732041,10.6087095 19.2490464,10.5 C18.2948188,10.5362365 17.1473299,11.140178 16.4588366,11.9494596 C15.9152893,12.56548 15.4200572,13.5317864 15.4200572,14.5222505 C15.4200572,14.6671964 15.4442149,14.8121424 15.4562937,14.8604577 C15.5166879,14.8725366 15.6133185,14.8846154 15.7099491,14.8846154 Z M12.6902416,29.5 C13.8618881,29.5 14.3812778,28.714876 15.8428163,28.714876 C17.3285124,28.714876 17.6546408,29.4758423 18.9591545,29.4758423 C20.2395105,29.4758423 21.0971074,28.292117 21.9063891,27.1325493 C22.8123013,25.8038779 23.1867451,24.4993643 23.2109027,24.4389701 C23.1263509,24.4148125 20.6743484,23.4122695 20.6743484,20.5979021 C20.6743484,18.1579784 22.6069612,17.0588048 22.7156707,16.974253 C21.4353147,15.1382708 19.490623,15.0899555 18.9591545,15.0899555 C17.5217737,15.0899555 16.3501271,15.9596313 15.6133185,15.9596313 C14.8161157,15.9596313 13.7652575,15.1382708 12.521138,15.1382708 C10.1536872,15.1382708 7.75,17.0950413 7.75,20.7911634 C7.75,23.0861411 8.64383344,25.513986 9.74300699,27.0842339 C10.6851558,28.4129053 11.5065162,29.5 12.6902416,29.5 Z" />
      </svg>
      Continue with Apple
    </button>
  );
}
