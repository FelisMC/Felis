import { rebase } from "@/components/server-config/config.utils";
import type { PatchUserRequest, UserView } from "@/lib/types";

export interface ProfileForm {
  username: string;
  email: string;
  role: UserView["role"];
}

export function profileOf(user: UserView): ProfileForm {
  return { username: user.username, email: user.email ?? "", role: user.role };
}

/** rebaseProfile takes over newly stored values for every field that still equals the one it started from. */
export function rebaseProfile(form: ProfileForm, stored: ProfileForm, next: ProfileForm): ProfileForm {
  return rebase(form, stored, next);
}

/** profilePatch holds only the edited fields. */
export function profilePatch(form: ProfileForm, stored: ProfileForm): PatchUserRequest {
  const patch: PatchUserRequest = {};
  if (form.username !== stored.username) patch.username = form.username;
  if (form.email !== stored.email) patch.email = form.email;
  if (form.role !== stored.role && form.role !== "owner") patch.role = form.role;
  return patch;
}
