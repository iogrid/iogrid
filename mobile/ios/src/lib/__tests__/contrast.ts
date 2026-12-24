// Which words of a screen are too pale to read (WCAG 2.2, 1.4.3: a contrast of 4.5)?
// Used by main-screen.test.tsx and contrast.test.tsx.

import type { ReactTestInstance } from 'react-test-renderer';

type Rgb = [number, number, number];
type Style = { color?: string; backgroundColor?: string; opacity?: number };

export const isHost = (node: ReactTestInstance) => typeof node.type === 'string';
export const textOf = (node: ReactTestInstance) => node.children.join('');

const flat = (style: unknown): Style => {
  if (typeof style === 'function') return flat(style({ pressed: false }));
  if (Array.isArray(style)) return Object.assign({}, ...style.map(flat));
  return (style as Style) || {};
};
const styleOf = (node: ReactTestInstance): Style => (isHost(node) ? flat(node.props.style) : {});

/** The colour `css` (#RRGGBB, or rgba(r, g, b, a)) over `below`. */
const over = (css: string, below: Rgb, opacity = 1): Rgb => {
  const [r, g, b, a = 1] = css.startsWith('#')
    ? [1, 3, 5].map((i) => parseInt(css.slice(i, i + 2), 16))
    : css.match(/[\d.]+/g)!.map(Number);
  return [r, g, b].map((v, i) => v * a * opacity + below[i] * (1 - a * opacity)) as Rgb;
};

const background = (node: ReactTestInstance | null): Rgb => {
  if (!node) return [NaN, NaN, NaN]; // no colour below: no contrast is enough
  const { backgroundColor } = styleOf(node);
  if (!backgroundColor || backgroundColor === 'transparent') return background(node.parent);
  return over(backgroundColor, backgroundColor.startsWith('#') ? [0, 0, 0] : background(node.parent));
};

const luminance = (rgb: Rgb) =>
  rgb
    .map((v) => v / 255)
    .map((v) => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4))
    .reduce((sum, v, i) => sum + v * [0.2126, 0.7152, 0.0722][i], 0);

/** How the words `color` stand out from what is behind `node`. */
const contrast = (node: ReactTestInstance, color: string) => {
  const below = background(node);
  const [light, dark] = [over(color, below, styleOf(node).opacity), below]
    .map(luminance)
    .sort((a, b) => b - a);
  return (light + 0.05) / (dark + 0.05);
};

/** All words of a screen, also in its text fields, with the contrast they have. */
export function words(root: ReactTestInstance): [text: string, contrast: number][] {
  return root.findAll(isHost).flatMap((node): [string, number][] => {
    const { color } = styleOf(node);
    const type = node.type as string;
    if (type === 'Text') return [[textOf(node), contrast(node, color!)]];
    if (type !== 'TextInput') return [];
    const { value, placeholder, placeholderTextColor } = node.props;
    return [value ? [value, contrast(node, color!)] : [placeholder, contrast(node, placeholderTextColor)]];
  });
}

export const paleWords = (root: ReactTestInstance) =>
  words(root)
    .filter(([, value]) => !(value >= 4.5))
    .map(([text, value]) => `${text}: ${value.toFixed(2)}`);
