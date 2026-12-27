import { BuildsSign, ComputersSign, ModelsSign, PhonesSign, VpnSign, type Icon } from "@/design/icons";
import type { ServiceKey } from "@/lib/services";

/** The sign of each service, the same on Home and on the public page. */
export const SIGNS: Record<ServiceKey, Icon> = { phones: PhonesSign, builds: BuildsSign, computers: ComputersSign, models: ModelsSign, vpn: VpnSign };
