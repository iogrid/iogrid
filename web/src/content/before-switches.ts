import { CLOSED, MAC_NEEDS } from "@/content/products";

const { macos, memory, withXcode, withoutXcode } = MAC_NEEDS;

const NO_LIMIT =
  "The machine passes on customers' internet traffic as long as the program runs, also while you use the machine. There is no limit on the amount or the hours yet.";

/**
 * What the pages say to owners until the installers fetch a program with a switch for each service
 * (programHasSwitches in src/lib/hosts.ts). Each page has the new sentence beside it. When that
 * program is out, this file and the setting go.
 */
export const BEFORE = {
  connection: NO_LIMIT,
  // /macs/new
  macNeeds: `An Apple chip, macOS ${macos} or newer, ${memory} GB of memory and ${withXcode.free} GB of free space; ${withoutXcode.free} GB if Xcode is not on it. A smaller Mac earns nothing today.`,
  macDisk: `It keeps ${withXcode.taken} GB of the disk for good, up to ${withoutXcode.taken} GB if Xcode is not on the Mac.`,
  macTools:
    "Two tools are installed for it, Tart and Softnet. Softnet, which keeps the work away from your home network, gets administrator rights.",
  macConnection: `${NO_LIMIT} Shared internet traffic is not paid yet.`,
  othersEarn: `Nothing yet: shared internet traffic is not paid yet. Today only a Mac earns, with an Apple chip and ${memory} GB of memory.`,
  // /providers
  command: `${CLOSED} Copy the command and run it on the machine: macOS and Linux on Intel and ARM, Windows on x64. ${NO_LIMIT}`,
  notPaid: "Work of your own earns nothing, and shared bandwidth is recorded but not paid yet.",
  mac: `With your yes it builds iOS apps, by invitation. That needs macOS ${macos} or newer, ${memory} GB of memory and ${withXcode.free} GB of free space. A smaller Mac shares its bandwidth and earns nothing today.`,
  pc: "Shares its bandwidth, and earns nothing today. Docker and GPU work are planned.",
  alwaysOn:
    "An always-on Linux box shares bandwidth around the clock, and earns nothing today. Docker and GPU work are planned.",
  onOrOff:
    "Stop the program and the machine passes on nothing. Limits on hours, amount or use of the processor are not applied to customer traffic yet.",
  slower:
    "It can: customer traffic takes a part of your internet connection, also while you use the machine, and there is no limit on it yet. A build takes most of the processors while it runs.",
  // /provider/schedule
  schedule:
    "They are saved here, but your machines do not receive them yet: a machine passes on customer traffic as long as the program on it runs.",
  // The terms for owners, P2.
  provide:
    "Bandwidth, measured in bytes. There is no cap yet: a machine passes on customer traffic as long as the iogrid program on it runs, and you can stop the program at any time. Idle computing time as well: CPU and GPU cycles for containers, which are planned, and iOS builds on a Mac, by invitation and only with your yes.",
} as const;
