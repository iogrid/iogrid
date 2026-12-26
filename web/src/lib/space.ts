/** Room on the disk of a Mac, in GB. */
export interface Space {
  free: number;
  needed: number;
}

/**
 * What a Mac says when its disk is too full, or null. The words are those of the program
 * (`too_little_space` in daemon/crates/workload-ios/src/mac.rs), which looks once a minute.
 */
export function tooLittle(says: string | undefined): Space | null {
  const found = /too little space: (\d+) GB free, (\d+) GB needed/.exec(says ?? "");
  if (!found) return null;
  const [free, needed] = [Number(found[1]), Number(found[2])];
  return free < needed ? { free, needed } : null;
}

/** "It needs 125 GB free, and this Mac has 49: make 76 GB free." */
export const makeRoom = ({ free, needed }: Space) =>
  `It needs ${needed} GB free, and this Mac has ${free}: make ${needed - free} GB free.`;

/** For a page that shows what the Mac says now. */
export const COUNTS_DOWN =
  "This number is new every minute while you delete. Empty the Trash too. With enough room the Mac goes on by itself.";
