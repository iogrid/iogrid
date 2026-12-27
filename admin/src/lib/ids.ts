/** The numbers that our services give, in small letters. */
const UUID = /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/;
const BUILD = /^[0-9a-f]{32}$/;

/** Of a person, a balance or a Mac. */
export const isUuid = (text: string | undefined): text is string => UUID.test(text ?? "");
export const isBuild = (text: string) => BUILD.test(text);
