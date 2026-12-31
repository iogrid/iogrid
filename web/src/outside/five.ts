import { SERVICES, type ServiceKey } from "@/lib/services";

/** The order of the public page, everywhere on it: what runs, and then what is coming. */
const ORDER: readonly ServiceKey[] = ["vpn", "phones", "builds", "models", "computers"];
export const FIVE = ORDER.map((key) => SERVICES.find((s) => s.key === key)!);
