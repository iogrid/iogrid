import { ApiError } from "@/lib/api";
import { protoEnumName } from "@/lib/proto-enum";

/** A team is a balance that several people use. Its owner is one; the others are admins and members. */

/** What GET /api/v1/workspaces/{id}/members answers. */
export interface TeamAnswer {
  members?: {
    membership?: { user_id?: { value?: string }; role?: number | string };
    primary_email?: string;
    display_name?: string;
  }[];
}

export type TeamRole = "OWNER" | "ADMIN" | "BILLING_ONLY" | "READ_ONLY";

export interface Person {
  id: string;
  mail: string;
  role: TeamRole;
}

/** Who was asked in and has not come yet. */
export interface Asked {
  id: string;
  address: string;
  role: TeamRole;
  asked_at: string;
}

/** What GET /api/v1/workspaces/{id}/invitations answers. */
export interface AskedAnswer {
  invitations?: Asked[];
  /** Whether an invitation to this team lets somebody into ioGrid who may not sign in yet. */
  opens?: boolean;
}

/** A key of the workspace, as GET /api/v1/customer/api-keys lists it. */
export interface TeamKey {
  created_at: string;
  revoked_at?: string | null;
  /** Nobody has written down who made it, so it does not end when that person goes. */
  no_maker?: boolean;
}

/** What somebody else has asked the reader. */
export interface Invitation {
  id: string;
  workspace: string;
  role: TeamRole;
  from: string;
  asked_at: string;
}

const ROLES: Record<number, string> = { 1: "ROLE_OWNER", 2: "ROLE_ADMIN", 3: "ROLE_BILLING_ONLY", 4: "ROLE_READ_ONLY" };
const RANK: Record<TeamRole, number> = { OWNER: 3, ADMIN: 2, BILLING_ONLY: 1, READ_ONLY: 1 };

/**
 * The owner first, then the admins, then the members, each by address. Who only looks gets the addresses of the
 * owner, the admins and their own: whom to ask, not who else is there.
 */
export function peopleOf(answer: TeamAnswer, me: string): Person[] {
  const roleOf = (role?: number | string) => (protoEnumName(role, ROLES) ?? "").replace("ROLE_", "") as TeamRole;
  const mine = answer.members?.find((m) => m.membership?.user_id?.value === me);
  const nobody = mine && !runs(roleOf(mine.membership?.role)) ? "Another member" : "Somebody without an address";
  return (answer.members ?? [])
    .map((m) => ({
      id: m.membership?.user_id?.value ?? "",
      mail: m.primary_email || m.display_name || nobody,
      role: roleOf(m.membership?.role),
    }))
    .sort((a, b) => (RANK[b.role] ?? 0) - (RANK[a.role] ?? 0) || a.mail.localeCompare(b.mail));
}

/** Brings people in, uses the balance, buys. */
export const runs = (role?: TeamRole) => role === "OWNER" || role === "ADMIN";

export const above = (mine: TeamRole | undefined, theirs: TeamRole) => mine !== undefined && RANK[mine] > RANK[theirs];

/** As the pages say it. */
export const WORD: Record<TeamRole, string> = { OWNER: "Owner", ADMIN: "Admin", BILLING_ONLY: "Member", READ_ONLY: "Member" };

export const MAY = {
  ADMIN: "Uses this balance: opens phones and sees what is on them, orders builds, starts programs, makes keys, buys GRID. Brings members in and takes them out.",
  READ_ONLY: "Sees the balance, the list of phones, the builds, and the programs with what they write. A member cannot open, order or start one yet.",
};

/** For the code `owner_or_admin_only`, whatever it was that a member has tried. */
export const NOT_A_MEMBER = "Only an owner or an admin of the team can do this. Ask one of them.";

/** What went wrong with a team, and what one can do now. */
export function teamTrouble(err: unknown): string {
  if (!(err instanceof ApiError)) return "There is no connection right now. Try again.";
  switch (err.code) {
    case "invalid_argument":
      return "This is not a mail address. Look at it once more.";
    case "already_exists":
      return "They are in this team already.";
    case "team_full":
      return "A team has at most 20 people, with those who are asked in. Take somebody out first.";
    case "too_many_asked":
      return "You have asked ten people in within 30 days. That is the most for now.";
    case "failed_precondition":
      return "The owner cannot leave: the balance is theirs.";
    case "permission_denied":
      return "Your role in this team does not allow that. Load the page again to see it.";
    case "not_found":
      return "That is not there any more. Here is what we see now.";
    default:
      return "That did not work. Try again in a moment.";
  }
}
