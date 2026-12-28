import type { TFunction } from "i18next";
import { sameValue } from "@/lib/rebase";
import type { ServerSettingsBase } from "@/lib/types";
import { rebaseForm, type EditServerForm } from "./config.utils";

/** The settings a save sends together with the value its edit started from. */
export interface GuardedSettings extends ServerSettingsBase {
  tags?: string[];
}

const GUARDED_LABELS = {
  tags: "edit_server_tags",
  extraPorts: "extra_ports_title",
  java_flags: "edit_startup_java_flags",
  args: "edit_startup_args",
  env: "edit_startup_env",
  stop_commands: "edit_startup_stop_commands",
} as const satisfies Record<keyof GuardedSettings, string>;

type GuardedKey = keyof typeof GUARDED_LABELS;

/** adoptTags makes the tags stored now the ones the edit started from and keeps edited ones in the form. */
export function adoptTags(form: EditServerForm, stored: EditServerForm, tags: string[]) {
  const next = { ...stored, tags };
  return { stored: next, form: rebaseForm(form, stored, next) };
}

/** changedElsewhere names the edited settings whose stored value is neither the one the edit started from nor the edited one. */
export function changedElsewhere(base: GuardedSettings, edited: GuardedSettings, latest: GuardedSettings): GuardedKey[] {
  return (Object.keys(GUARDED_LABELS) as GuardedKey[]).filter(
    (key) => edited[key] !== undefined && !sameValue(latest[key], base[key]) && !sameValue(latest[key], edited[key]),
  );
}

function describeChange(key: GuardedKey, latest: GuardedSettings, t: TFunction): string {
  const name = t(GUARDED_LABELS[key]);
  // Startup settings can hold secrets, so only their names are shown.
  if (key !== "tags" && key !== "extraPorts") return name;
  const values = key === "tags" ? latest.tags : latest.extraPorts?.map(({ port, protocol }) => `${port}/${protocol}`);
  if (!values?.length) return t("settings_conflict_empty", { name });
  return t("settings_conflict_current", { name, value: values.join(t("settings_list_separator")) });
}

/** conflictText says which edited settings somebody else changed in the meantime and what another save does to them. */
export function conflictText(base: GuardedSettings, edited: GuardedSettings, latest: GuardedSettings, t: TFunction): string {
  const keys = changedElsewhere(base, edited, latest);
  if (keys.length === 0) return t("common:settings_rebased");
  const fields = keys.map((key) => describeChange(key, latest, t)).join(t("settings_list_separator"));
  return t("settings_conflict", { fields });
}
