export const $ = (id) => document.getElementById(id)

/** Only what is new is written, so that nobody hears the same twice. */
export function text(element, words) {
  if (element.textContent !== words) element.textContent = words
}

/** `trouble`: what has happened, and what one can do. */
export function showTrouble(box, trouble) {
  if (trouble) {
    text(box.querySelector('b'), trouble[0])
    text(box.querySelector('span'), trouble[1])
  }
  box.hidden = !trouble
}
