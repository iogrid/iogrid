import type { PhoneForm } from "@/design/phone";
import type { Hello } from "@/lib/demo/protocol";

/**
 * How large a phone is: four words, and never a list of models. Only the machine knows the form behind each
 * (docs/contracts/demo-v1/sizes.json), and the page knows it by its points.
 */
export type PhoneSize = PhoneForm;

/** So many points each is wide and high. */
export const POINTS: Record<PhoneSize, [number, number]> = {
  small: [360, 640],
  normal: [411, 914],
  large: [448, 996],
  tablet: [800, 1280],
};

export const SIZE: Record<PhoneSize, string> = { small: "Small", normal: "Normal", large: "Large", tablet: "Tablet" };

/** What somebody takes with it. */
export const MEANS: Record<PhoneSize, string> = {
  small: "As small phones are, and many older ones.",
  normal: "As most phones are today.",
  large: "As the largest phones are.",
  tablet: "As tablets of about 10 inches are.",
};

/** "Shown on a tablet." */
export const ON: Record<PhoneSize, string> = { small: "a small phone", normal: "a normal phone", large: "a large phone", tablet: "a tablet" };

/** The size that an open phone really has, by what its machine says. Nothing: it is none of ours. */
export function sizeOf({ width, height, scale }: Pick<Hello, "width" | "height" | "scale">): PhoneSize | undefined {
  if (!scale) return undefined;
  const [short, long] = [Math.min(width, height) / scale, Math.max(width, height) / scale];
  return (Object.keys(POINTS) as PhoneSize[]).find((size) => Math.abs(POINTS[size][0] - short) < 2 && Math.abs(POINTS[size][1] - long) < 2);
}

/** One sentence, where the machine under it could not make the size that its owner has chosen. */
export function anotherSize(wanted: PhoneSize | undefined, hello?: Hello): string | undefined {
  const is = hello && sizeOf(hello);
  if (!wanted || !is || is === wanted) return undefined;
  return `This time it opened as ${ON[is]}: the Mac under it cannot do ${ON[wanted]} yet. All that is on it is the same.`;
}
