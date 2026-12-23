import type { UserView } from "@/lib/types";

/** userIdentity is how the fleet names an account as an owner: its email, or its username without one. */
export function userIdentity(user: Pick<UserView, "username" | "email">): string {
  return user.email || user.username;
}
