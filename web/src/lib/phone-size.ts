import type { PhoneForm } from "@/design/phone";
import type { Hello } from "@/lib/demo/protocol";
import { platformOf, type Platform } from "@/lib/platform";

/**
 * How large a phone is: four words, and never a list of models. Only the machine knows the form behind each
 * (docs/contracts/demo-v1/sizes.json), and the page knows it by its points.
 */
export type PhoneSize = PhoneForm;

/** So many points each is wide and high. */
export const POINTS: Record<Platform, Record<PhoneSize, [number, number]>> = {
  android: { small: [360, 640], normal: [411, 914], large: [448, 996], tablet: [800, 1280] },
  ios: { small: [375, 667], normal: [402, 874], large: [440, 956], tablet: [820, 1180] },
};

export const SIZE: Record<PhoneSize, string> = { small: "Small", normal: "Normal", large: "Large", tablet: "Tablet" };

/** What somebody takes with it. */
export const MEANS: Record<Platform, Record<PhoneSize, string>> = {
  android: {
    small: "As small phones are, and many older ones.",
    normal: "As most phones are today.",
    large: "As the largest phones are.",
    tablet: "As tablets of about 10 inches are.",
  },
  ios: {
    small: "As the small iPhones with a Home button are.",
    normal: "As most iPhones are today.",
    large: "As the largest iPhones are.",
    tablet: "An iPad of 11 inches.",
  },
};

/** "Shown on a tablet." */
export const ON: Record<Platform, Record<PhoneSize, string>> = {
  android: { small: "a small phone", normal: "a normal phone", large: "a large phone", tablet: "a tablet" },
  ios: { small: "a small iPhone", normal: "a normal iPhone", large: "a large iPhone", tablet: "an iPad" },
};

/** So many points the picture of a machine may be off: it is made of whole blocks. */
const OFF = 3;

/** The size that an open phone really has, by what its machine says. Nothing: it is none of ours. */
export function sizeOf(hello: Pick<Hello, "width" | "height" | "scale" | "platform">): PhoneSize | undefined {
  const { width, height, scale } = hello;
  const its = POINTS[platformOf(hello)!];
  if (!scale || !its) return undefined;
  const [short, long] = [Math.min(width, height) / scale, Math.max(width, height) / scale];
  return (Object.keys(its) as PhoneSize[]).find((size) => Math.abs(its[size][0] - short) < OFF && Math.abs(its[size][1] - long) < OFF);
}

/** One sentence, where the machine under it could not make the size that its owner has chosen. */
export function anotherSize(wanted: PhoneSize | undefined, hello?: Hello): string | undefined {
  const is = hello && sizeOf(hello);
  if (!wanted || !is || is === wanted) return undefined;
  const on = ON[platformOf(hello)!];
  return `This time it opened as ${on[is]}: the Mac under it cannot do ${on[wanted]} yet. All that is on it is the same.`;
}
