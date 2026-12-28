import type { TFunction } from "i18next";
import type { UserView } from "@/lib/types";

/** accountLabel shows an account as its in-game name with the username beside it, or as the only one of the two it has. */
export function accountLabel(account: Partial<Pick<UserView, "username" | "player_name">>, t: TFunction): string {
  const { username = "", player_name: player = "" } = account;
  if (!player || !username || player === username) return player || username;
  return t("common:account_label", { player, username });
}

/** userIdentity is how the fleet names an account as an owner: its email, or its username without one. */
export function userIdentity(user: Pick<UserView, "username" | "email">): string {
  return user.email || user.username;
}
