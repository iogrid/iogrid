import type { Route } from "next";
import Link from "next/link";

/** The public page of prices leads to the same folder. */
const FOLDER = "https://github.com/iogrid/iogrid/blob/main/docs/how-to";

/** How a tool orders a build, from the key to the finished file. */
export const Guides = () => (
  <div className="row">
    <Link className="txt" href={`${FOLDER}/submit-ios-build.md` as Route}>
      Guide for iPhone apps
    </Link>
    <Link className="txt" href={`${FOLDER}/build-an-android-app.md` as Route}>
      Guide for Android apps
    </Link>
  </div>
);
