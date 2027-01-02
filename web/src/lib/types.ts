/**
 * Lightweight TypeScript shapes for the JSON envelopes the gateway-bff
 * emits. We do NOT use the generated protobuf classes for the wire path
 * (they're large, runtime-dependent on @bufbuild/protobuf, and the BFF
 * serialises plain JSON anyway). These interfaces are derived from the
 * proto3 → JSON canonical mapping (camelCase field names, ISO-8601 for
 * timestamps, decimal-as-string for int64+, etc.).
 *
 * Keep this file the ONLY place where API JSON shapes are declared so a
 * BFF contract drift is fixed in one location.
 */

// ---- shared ---------------------------------------------------------------

export interface ApiError {
  code: string;
  message: string;
}

export interface UUIDValue {
  value: string;
}

/**
 * Money mirrors `iogrid.common.v1.Money` as serialised by gateway-bff via
 * protojson (proto3-JSON). The canonical wire shape is
 * `{ currency, micros }` where `micros` is an int64 amount in millionths of
 * the major unit, emitted as a decimal STRING per proto3 int64 mapping
 * (e.g. 1.5 $GRID → { currency: "GRID", micros: "1500000" }).
 *
 * The legacy `{ currencyCode, amount }` fields are kept optional for
 * forwards/backwards compatibility with any caller still on the old
 * (incorrect) stdlib snake-case path; new code should read via
 * `moneyMajorUnits` / `moneyCurrency` (see format.ts) rather than touching
 * these fields directly. See #633.
 */
export interface Money {
  /** ISO-4217 / native ("GRID") currency code. proto field: currency. */
  currency?: string;
  /** int64 micros (1 unit == 1_000_000), proto3 maps to a string. */
  micros?: string | number;
  /** @deprecated legacy alias for `currency` — pre-#633 shape. */
  currencyCode?: string;
  /** @deprecated legacy decimal-string amount — pre-#633 shape. */
  amount?: string;
  /** Optional power-of-ten the amount is divided by (e.g. 2 → cents). */
  nanos?: number;
}

export interface TimeWindow {
  start?: string;
  end?: string;
}

/**
 * proto3 `google.protobuf.Timestamp` as marshalled by Go's
 * `encoding/json` (the path the BFF uses today — NOT `protojson`).
 * `seconds` is a uint64 that may arrive as either a number or a
 * decimal string depending on Go's marshaller. `seconds === 0` /
 * `"0"` / `undefined` means "never observed".
 */
export type ProtoTimestamp = { seconds?: string | number; nanos?: number };

// ---- identity / account ---------------------------------------------------

/**
 * Identifier — mirrors `iogrid.identity.v1.Identifier`.
 *
 * gateway-bff's GetMe now serialises with **protojson** (canonical
 * proto3-JSON: camelCase field names, enum-as-string) — see #801. The
 * canonical fields below (`verifiedEmail`, `kind:"IDENTIFIER_KIND_…"`)
 * are therefore the primary shape. The snake_case twins are retained as
 * a transition fallback so a response from an older BFF revision (stdlib
 * `encoding/json`: `verified_email`, `kind:2`) — e.g. a stale pod during
 * a rolling deploy, or a cached payload — still renders rather than
 * collapsing the list to its empty state. `kind` accepts `number |
 * string` so both the numeric tag (legacy) and the SCREAMING_SNAKE_CASE
 * proto name (canonical) decode via `identifierKindLabel`. See #371 +
 * #314 + #630/#633 for the broader serialization-class history.
 */
export interface Identifier {
  id?: UUIDValue;
  /**
   * IdentifierKind. Canonical proto3-JSON delivers the
   * SCREAMING_SNAKE_CASE string (`"IDENTIFIER_KIND_MAGIC_LINK"`); the
   * legacy stdlib path delivered the numeric tag (`2`). Both decode via
   * `IdentifierKindNames` in `proto-enum.ts`.
   */
  kind: number | string;
  /** Canonical (protojson): verified email of an email-bound identifier. */
  verifiedEmail?: string;
  /** Provider subject (OAuth `sub`, Solana pubkey, …) — never an email. */
  subject?: string;
  /** Canonical (protojson): RFC3339 string. */
  createdAt?: string;
  /** Canonical (protojson): RFC3339 string. */
  lastUsedAt?: string;

  // Snake_case fallback shape — the pre-#801 stdlib `encoding/json` wire.
  // Kept so a stale BFF pod or cached payload still renders.
  /** @deprecated stdlib wire; use `verifiedEmail`. */
  verified_email?: string;
  /** @deprecated stdlib wire; use `createdAt`. */
  registered_at?: { seconds?: string | number; nanos?: number } | string;
  /** @deprecated stdlib wire; use `lastUsedAt`. */
  last_used_at?: { seconds?: string | number; nanos?: number } | string;

  // Legacy fields (pre-#371 — kept to avoid breaking callers that
  // still read them; new code should use the fields above).
  /** @deprecated use `verifiedEmail` presence instead. */
  verified?: boolean;
  /** @deprecated use `verifiedEmail` or `subject`. */
  value?: string;
}

export interface User {
  id?: UUIDValue;
  displayName: string;
  primaryEmail: string;
  roles: string[];
  createdAt?: string;
}

export interface MeResponse {
  user: User;
  identifiers: Identifier[];
}

export interface Session {
  // gateway-bff returns the Connect-RPC JSON envelope of the canonical
  // identityv1.Session message, which uses snake_case field names per
  // the proto3-JSON mapping. We surface both spellings here so older
  // callers that referenced the camelCase aliases keep compiling
  // alongside the /account/sessions panel that consumes the canonical
  // names (issue #322).
  //
  // `id` carries the session UUID. Connect-RPC wraps it as
  // {value: "<uuid>"}; the older chi JSON twin emits a bare string —
  // both shapes are tolerated so the panel can pick whichever the
  // current call site returned.
  id?: UUIDValue | string;
  user_id?: UUIDValue | string;
  // Canonical protobuf-JSON fields (issue #322).
  user_agent?: string;
  ip_address?: string;
  created_at?: string;
  last_used_at?: string;
  expires_at?: string;
  is_current?: boolean;
  // Legacy camelCase aliases kept for backward compatibility with the
  // earlier hand-rolled JSON shape. The panel reads via the
  // sessionFieldShim helper which falls back across both.
  userAgent?: string;
  ipAddress?: string;
  createdAt?: string;
  lastSeenAt?: string;
  current?: boolean;
}

export interface ListSessionsResponse {
  sessions: Session[];
}

// ---- provider dashboard ---------------------------------------------------

export type SchedulerState =
  | "ACTIVE"
  | "PAUSED_BANDWIDTH_CAP"
  | "PAUSED_CPU_CAP"
  | "PAUSED_MEMORY_CAP"
  | "PAUSED_OUTSIDE_CALENDAR"
  | "PAUSED_USER_ACTIVE"
  | "PAUSED_OPERATIONS"
  | "UNSPECIFIED";

export type EventKind =
  | "EVENT_KIND_WORKLOAD_DISPATCHED"
  | "EVENT_KIND_WORKLOAD_COMPLETED"
  | "EVENT_KIND_WORKLOAD_BLOCKED"
  | "EVENT_KIND_SCHEDULER_TRANSITION"
  | "EVENT_KIND_ABUSE_FLAGGED"
  | "EVENT_KIND_EARNINGS_CREDITED"
  // Internal stream-keepalive heartbeat (#323). Backed by
  // providers.v1.EventKind.EVENT_KIND_KEEPALIVE=7. The gateway-bff
  // SSE proxy drops these so they should never reach the browser,
  // but the union carries the variant so defence-in-depth code in
  // feed.tsx (and any future consumer) can switch on it safely.
  | "EVENT_KIND_KEEPALIVE"
  | "EVENT_KIND_UNSPECIFIED";

export type WorkloadType =
  | "WORKLOAD_TYPE_BANDWIDTH"
  | "WORKLOAD_TYPE_DOCKER"
  | "WORKLOAD_TYPE_GPU"
  | "WORKLOAD_TYPE_IOS_BUILD"
  | "WORKLOAD_TYPE_ANDROID_BUILD"
  | "WORKLOAD_TYPE_UNSPECIFIED";

export interface AuditEvent {
  id?: UUIDValue;
  providerId?: UUIDValue;
  /**
   * gateway-bff serialises Connect-Go proto structs with `encoding/json`,
   * so enum fields arrive as numeric tags. The string-union form is
   * preserved for forwards-compatibility with proto3-JSON callers. See #314.
   */
  kind: EventKind | number;
  occurredAt?: string;
  workloadType: WorkloadType | number;
  category: string;
  customerDisplayName: string;
  destinationSummary: string;
  /** uint64 → JSON string per proto3 canonical mapping. */
  bytes: string;
  metadata?: Record<string, string>;
}

export interface EarningsSummary {
  providerId?: UUIDValue;
  window?: TimeWindow;
  totalEarned?: Money;
  byWorkloadType?: Record<string, Money>;
}

export interface GetEarningsSummaryResponse {
  summary?: EarningsSummary;
}

// ---- What the owner of the machines earns (ADR 0009) ----------------------
// Amounts are whole numbers of 0.000000001 $GRID, as strings.

export interface EarningSum {
  builds: number;
  amount: string;
}

export interface OwnerPayout {
  id: string;
  wallet: string;
  builds: number;
  amount: string;
  created_at: string;
  paid_at?: string;
  signature?: string;
  returned_at?: string;
  return_reason?: string;
}

export interface OwnerEarnings {
  /** The Solana cluster of the payouts, "devnet". */
  network: string;
  /** Percent of what the customer paid. */
  share: number;
  /** The sum of the states below. */
  earned: EarningSum;
  held: EarningSum;
  waiting: EarningSum;
  payable: EarningSum;
  in_payout: EarningSum;
  paid: EarningSum;
  /** All that ever went into the balance of his own workspace, also what he has used since. */
  credited?: EarningSum;
  /**
   * How much of the balance of his own workspace, the first one that is his, he has earned. It is there as soon as
   * earned tokens go into that balance and pay for phones and builds, also as "0"; what is in it is in none of the sums above.
   */
  in_balance?: string;
  /** Where it goes: into that balance, or to his own wallet. He chooses it. */
  goes_to?: "balance" | "wallet";
  next_payable_at?: string;
  stopped: boolean;
  /** From which amount on it is paid out, and how much time is between two payouts. None: nothing is paid out. */
  paying_out?: { from: string; every_seconds: number };
  payouts: OwnerPayout[];
}

/** The wallet an owner is paid to. A new one waits before it is used. */
export interface PayoutWallet {
  id: string;
  address: string;
  set_at: string;
  usable_at: string;
  usable: boolean;
  /** The wallet that an undo brings back. */
  before?: string;
  /** It was connected with Ping. */
  ping?: boolean;
}

export interface OwnerWallet {
  network: string;
  wallet: PayoutWallet | null;
  /** He can connect a Ping wallet. */
  connects_ping?: boolean;
}

/** One try to connect a Ping wallet. Only the browser that began it knows its id. */
export interface PingAsk {
  id: string;
  state: "waiting" | "proven" | "connected" | "too_old";
  /** What opens Ping, while it waits. */
  link?: string;
  /** The first four characters of the wallet that has answered, and the last four. */
  starts_with?: string;
  ends_in?: string;
  good_until?: string;
}

/** What the wallet signs, once and until `good_until`. */
export interface WalletAsk {
  number: string;
  text: string;
  good_until: string;
}

export type EarningState =
  | "waiting"
  | "payable"
  | "in_payout"
  | "paid"
  /** In the balance of his own workspace. */
  | "credited"
  | "held"
  | "refunded"
  | "own"
  | "unknown"
  /** Its parts are not all in the same state: it ran for long and is paid part by part. */
  | "several";

export interface EarningBuild {
  build_id: string;
  provider_id: string;
  /** It was a phone, and no app that was built. Not from a billing-svc before December 27. */
  phone?: boolean;
  /** It was somebody's program, and with `ai` the answers of a model. */
  program?: boolean;
  ai?: boolean;
  /** When its minutes ran. This and what is optional below: not from a billing-svc before December 26. */
  from?: string;
  to?: string;
  minutes: number;
  /** What the customer paid. */
  charged?: string;
  /** The owner's share of it. */
  amount: string;
  /** Of the amount, as the next four; what is left is held back. */
  paid: string;
  /** What is in his balance. Not from a billing-svc before it went there. */
  credited?: string;
  in_payout?: string;
  payable?: string;
  waiting?: string;
  state: EarningState;
  /** A phone that goes on earning. */
  running: boolean;
  /** When it was charged the last time. */
  closed_at: string;
  payable_from: string;
  /** When all that waits can be paid out. */
  waits_until?: string;
  paid_at?: string;
  /** Of its transfer. None when it was paid with several. */
  signature?: string;
}

export interface EarningBuildsPage {
  builds: EarningBuild[];
  more: boolean;
}

export interface ResourceCaps {
  bandwidthCapGbPerMonth: number;
  cpuCapPercent: number;
  memoryCapPercent: number;
  gpuCapPercentWhenIdle: number;
  gpuCapPercentWhenActive: number;
}

export interface CalendarWindow {
  /** ISO weekdays, 1 = Monday .. 7 = Sunday. */
  daysOfWeek: number[];
  startLocalTime: string;
  endLocalTime: string;
  timezone: string;
}

export interface CalendarSchedule {
  windows: CalendarWindow[];
}

export interface IdleDetection {
  enabled: boolean;
  idleThresholdSeconds: number;
}

export interface CategoryOptIn {
  allowedCategories: string[];
  disallowedCategories: string[];
}

export interface DestinationPolicy {
  destinationBlocklist: string[];
  perCustomerMinutesCap: number;
}

export interface SchedulingConfig {
  providerId?: UUIDValue;
  caps?: ResourceCaps;
  calendar?: CalendarSchedule;
  idle?: IdleDetection;
  categoryOptIn?: CategoryOptIn;
  destinationPolicy?: DestinationPolicy;
  updatedAt?: string;
}

export interface CurrentUsageSnapshot {
  bandwidthUsedBytesThisMonth: string;
  cpuPercent: number;
  memoryPercent: number;
  gpuPercent: number;
  idleSeconds: number;
}

export interface GetCurrentStateResponse {
  /**
   * gateway-bff serialises Connect-Go proto structs with `encoding/json`,
   * which emits enums as numeric tags. We accept either form on the wire
   * and decode at the call site via `protoEnumName()`. See #314.
   */
  state: SchedulerState | number;
  usage?: CurrentUsageSnapshot;
  reason?: string;
}

/**
 * What a machine says of itself (`iogrid.providers.v1.HostInfo`), as protojson sends
 * it: camelCase, enums by name, a uint64 as a string. ListProviders leaves out what is
 * empty, gateway-bff does not.
 */
export interface HostInfo {
  platform?: string;
  architecture?: string;
  /** With the name of the system, such as "macOS 26.5.1 Tahoe". */
  osVersion?: string;
  /** Version of the iogrid program. */
  daemonVersion?: string;
  totalMemoryMib?: string | number;
  cpuModel?: string;
  cpuLogicalCores?: number;
  /** "Mac16,10" of a Mac, else "laptop", "desktop" or "server". Older programs do not say it. */
  model?: string;
}

/**
 * ProviderRef mirrors `iogrid.providers.v1.Provider` as gateway-bff sends it in
 * the `providers` list of /provide/dashboard and /provide/schedule: protojson,
 * so camelCase names, enum names as strings and RFC 3339 times.
 */
export interface ProviderRef {
  id?: UUIDValue;
  ownerUserId?: UUIDValue;
  displayName?: string;
  /** Such as "PROVIDER_STATUS_ACTIVE". */
  status?: string;
  hostInfo?: HostInfo | null;
  /** What the program says it can do. Nothing before its first report. */
  capabilities?: {
    /** Such as "WORKLOAD_TYPE_BANDWIDTH". */
    supportedWorkloadTypes?: string[];
    iosBuildEnabled?: boolean;
    androidBuildEnabled?: boolean;
  } | null;
  /** Whether ioGrid has checked the machine, and how far its owner's question for that is. */
  buildCheck?: {
    checked?: boolean;
    askedAt?: string | null;
    /** None: the question is open. */
    answeredAt?: string | null;
    /** Why, in the words of ioGrid. */
    reason?: string;
  } | null;
  /** What it was added for, such as "WORKLOAD_TYPE_IOS_BUILD". None: there is no limit. One without a kind: nothing. */
  onlyKinds?: { kinds?: string[] } | null;
  registeredAt?: string | null;
  /** Pairing sets it, and every heartbeat (5 s) of the running daemon. */
  lastSeenAt?: string | null;
  /**
   * Per-owner primary-daemon flag (#325). When the caller owns ≥2
   * paired daemons the schedule editor renders a picker that lets the
   * owner re-elect which is primary; non-primary rows show a "Set as
   * primary" button. At most one row per owner has isPrimary=true
   * (enforced by a partial unique index in providers-svc).
   */
  isPrimary?: boolean;
}

/** Answer of POST /api/v1/provide/pairing-tokens (#859). */
export interface PairingToken {
  /** Names the token in PairingState requests. */
  id: string;
  token: string;
  /** Server clock. */
  expires_at: string;
  /** Seconds from now, for a browser whose clock is wrong. */
  expires_in: number;
}

/** Answer of GET /api/v1/provide/pairing-tokens/{id}. */
export type PairingState =
  | { state: "waiting" | "expired" }
  /** paired: the program on the machine has not reported in since. */
  | { state: "paired" | "online"; machine: { id: string; name: string } };

export interface ProviderDashboard {
  earnings?: GetEarningsSummaryResponse;
  state?: GetCurrentStateResponse;
  recent_events?: AuditEvent[];
  /**
   * False when the caller owns zero paired providers. The web layer
   * MUST gate on this flag and render the "Install daemon" empty-state
   * instead of the skeleton dashboard with em-dash placeholders.
   * Backed by gateway-bff `providerDashboard.HasProvider` (issues #305
   * / #313). When true, `providers` carries the paired-machine
   * identities for the card of the machines (#318). `state` is that of the
   * first one; `?provider_id=` asks for another.
   */
  has_provider?: boolean;
  providers?: ProviderRef[] | null;
  /**
   * What each Mac that has asked for work in the last minutes says about builds and phones,
   * by its id. null: not known now.
   */
  macs?: Record<string, MacSays> | null;
  /** Which version of the program each machine has, by its id. null: not known now. */
  programs?: Record<string, MachineProgram> | null;
  /** What this person has answered to the terms for owners. null or nothing: not known now. */
  terms?: OwnerTerms | null;
  /** What runs on all of his machines now. null: not known now. */
  running?: RunningNow[] | null;
}

/** The newest versions of the terms for owners with a yes, and with an answer at all: dates, or empty. */
export interface OwnerTerms {
  accepted: string;
  answered: string;
}

/** A build or a phone that runs, counted as its customer pays it. */
export interface RunningNow {
  /** The same as in EarningBuild. */
  build_id: string;
  provider_id: string;
  phone: boolean;
  /** Somebody's program. */
  program?: boolean;
  /** With the one that has begun. 0: none counts yet. */
  minutes: number;
  /** What the customer pays for it so far, also what is booked already. */
  charged: string;
  /** The owner ordered it himself. */
  own: boolean;
}

/** Which version of the program a machine has, and which one it should have (docs/adr/0012). */
export interface MachineProgram {
  version: string;
  /** "macos", "linux" or "windows". */
  platform: string;
  /** What it said last. "old": it is from before this question. */
  state: "current" | "offered" | "fetching" | "waiting" | "installing" | "failed" | "old";
  customers: number;
  /** Why the newer one does not come. */
  why?: string;
  /** It can take a new version without its owner in front of it. */
  can: boolean;
  /** Its owner wants each one by itself. */
  always: boolean;
  /** None: there is no newer one for it. */
  wanted?: {
    version: string;
    /** It comes without a yes, or its owner has said yes. */
    go: boolean;
    /** Customers are not waited for. */
    now: boolean;
    /** From then on it gets no orders without it. */
    by?: string;
    /** What is new, in one line. */
    what?: string;
  };
  /** That time is over. */
  refused: boolean;
  /** Since when its owner has paused the machine on the website. Only that can be taken back there. */
  paused_at?: string;
  /** Another one of his, silent since this one was added: he is asked whether it is this one, set up again. */
  same_as?: { id: string; name: string; seen_at: string };
  /** The program that was there before it was set up again has spoken since, at this time: there are two computers. */
  old_key_seen_at?: string;
  /** Since when ioGrid has stopped it, and the reason. There is no reason where it was stopped in another account. */
  stopped_at?: string;
  stopped_why?: string;
  /** What its internet connection counts as, measured by our server. Undefined: that server is from before this. */
  uplink?: { kind: "home" | "datacenter" | "unknown"; address: "fixed" | "changing" | "unknown" };
}

export interface MacSays {
  /** Empty: it can take one. "preparing: ..." passes by itself. */
  cannot_build: string;
  /** Why it cannot get another image than it has: too little space for the iPhone, for example. */
  cannot_fetch?: string;
  /** Its owner has changed what it does. It takes that over when nothing runs there any more. */
  renews?: boolean;
  /** It hears what he switches off here. An older program does not. */
  hears?: boolean;
}

export interface GetSchedulingConfigResponse {
  config?: SchedulingConfig;
  /**
   * False when the caller owns zero paired providers. Same gating
   * contract as ProviderDashboard.has_provider — UI renders the
   * "Install daemon" empty-state instead of the default form (#313).
   */
  has_provider?: boolean;
  providers?: ProviderRef[] | null;
}

export interface UpdateSchedulingConfigResponse {
  config?: SchedulingConfig;
}

// ---- customer -------------------------------------------------------------

/** As gateway-bff says it (handlers/apikeys.go), which is not the message of billing-svc. */
export interface APIKey {
  id: string;
  workspace_id: string;
  label: string;
  /** Its beginning and its last four characters. */
  prefix: string;
  /** What alone it is good for. Without it: the VPN and the AI. */
  scope?: "ai" | "programs" | "builds";
  /** What the builds that it orders may cost in 24 hours, as in `lib/grid.ts`. Without it: as much as there is. */
  daily_limit?: string;
  created_at: string;
  /** Plaintext is only returned on create. */
  plaintext?: string;
}

export interface ListAPIKeysResponse {
  keys: APIKey[];
}

export interface UsageRow {
  /** See AuditEvent.kind — same JSON-wire caveat. */
  workloadType: WorkloadType | number;
  bytes: string;
  computeMillicpuSeconds: string;
  /** The minutes of a build or of a phone in the browser. Their price stands in the ledger, not here. */
  buildMinutes: string;
  costMicros: string;
  bucketStart: string;
}

export interface ListUsageResponse {
  rows: UsageRow[];
}

// ---- VPN ------------------------------------------------------------------

export interface VPNAccount {
  tier: string;
  status: string;
  bandwidth_used_bytes: number;
  bandwidth_quota_bytes: number;
  upgrade_available: boolean;
}

// ---- the tokens of a workspace --------------------------------------------

/** Something that changed what a workspace can use. */
export interface BalanceLine {
  id: number;
  at: string;
  kind: "grant" | "topup" | "takeback" | "close" | "refund" | "storage" | "vpn" | "vpn_gb" | "send" | "send_back" | (string & {});
  /** With its sign. */
  amount: string;
  /** What was used, for a build. */
  minutes?: number;
  /** It was a phone in the browser and no build. */
  phone?: boolean;
  /** It was a program, or answers of an AI model, which have no minutes. */
  program?: boolean;
  ai?: boolean;
  /** Of `storage`, which is one phone for one day: so much was saved in it. */
  gb?: number;
  /** Of `earned`, which is one day: so many builds, opened phones and programs brought it, and with `ai` answers of a model too. */
  builds?: number;
  phones?: number;
  programs?: number;
  /** From a test payment: nobody was charged. */
  test?: boolean;
  /** The purchase that it came from. */
  topup?: string;
  /**
   * Of a send, and of what came back: the last four characters of the wallet. This one, the
   * transfer and the reason are only there for an owner or admin of the workspace.
   */
  ends_in?: string;
  /** Of a send: how far it is. */
  state?: SendState;
  /** Of one that has arrived: its transfer. */
  signature?: string;
  /** Why it came back. */
  reason?: string;
}

export type SendState = "on_its_way" | "arrived" | "came_back";

/** Tokens that somebody sent from the balance to his wallet. */
export interface Send {
  id: string;
  amount: string;
  ends_in: string;
  state: SendState;
  at: string;
  signature?: string;
  reason?: string;
}

/** What he can send to his wallet now (GET /api/v1/customer/billing/sends). */
export interface Sending {
  offered: boolean;
  /** It is an admin who asks: only the owner of the workspace sends. */
  owner_only?: boolean;
  least: string;
  most: string;
  /** Of the balance: bought too lately. */
  waits: string;
  /** The room that is left today. */
  today: string;
  last?: Send;
}

/** What a build or a phone that runs has cost so far. The books have a line for it when it has ended. */
export interface BalanceRun {
  build_id: string;
  phone?: boolean;
  /** When it began to cost something. */
  since: string;
  minutes: number;
  amount: string;
}

/**
 * What a workspace has at this moment (GET /api/v1/customer/credit). Amounts are whole numbers
 * of 0.000000001 GRID in a string: see lib/grid.ts.
 */
export interface CustomerCredit {
  /** With what is held, and less every minute that what runs now has begun. */
  balance: string;
  /** What something new can use. */
  available: string;
  /** Held for what runs now. */
  reserved: string;
  /** What runs now has used so much of it. */
  used: string;
  /** The part of it that is of programs and of AI: they are not in `runs`. */
  programs_used?: string;
  /** One by one, the newest first: with `programs_used` they are `used`. Not there when nothing runs, or when nobody can say it. */
  runs?: BalanceRun[];
  /**
   * For how many minutes the balance lasts: `open` for all phones that are open now, together, and `phone` for
   * one more that was not open today. No service says more than 90 days.
   */
  minutes?: { open?: number; phone: number };
  frozen: boolean;
}

/** The books of a workspace (GET /api/v1/customer/billing/balance): a minute is in them when its build has ended. */
export interface CustomerBalance {
  available: string;
  /** Held for what runs now. */
  reserved: string;
  frozen: boolean;
  /** Of an iPhone build, "0" while there is none. */
  price_per_minute: string;
  /** Less is free than a usual build needs. */
  low: boolean;
  /** The newest first. */
  lines: BalanceLine[];
}

// ---- admin ----------------------------------------------------------------

/**
 * AbuseFilterRule mirrors the proto-generated JSON shape
 * (`iogrid.antiabuse.v1.FilterRule`) produced by gateway-bff. Field
 * names follow Go's encoding/json snake_case tags emitted by
 * protoc-gen-go (NOT camelCase). See #298 — the previous typing
 * referenced ghost fields (`pattern`, `kind`, `reason`, `created_at`)
 * that the backend never populated, so every row rendered blank.
 *
 * `last_updated_at` may arrive as either an RFC3339 string (if the
 * upstream ever switches to `protojson`) or — as today — the
 * stdlib-encoded `*timestamppb.Timestamp` struct
 * `{seconds, nanos}` (#304). Renderers MUST normalise before display.
 */
export interface AbuseFilterRule {
  id: string;
  slug: string;
  description: string;
  version: string;
  last_updated_at?: string | ProtoTimestamp | null;
}

/**
 * ListFiltersResponse mirrors `iogrid.antiabuse.v1.ListFiltersResponse`.
 * Field names use snake_case to match the proto-generated JSON.
 */
export interface ListFiltersResponse {
  rules?: AbuseFilterRule[];
  ruleset_hash?: string;
}
