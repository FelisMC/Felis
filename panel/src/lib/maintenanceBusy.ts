import type { TFunction } from "i18next";

// How the refusals of maintenance.go begin, by what holds the world.
const HOLDER_KEYS: Readonly<Record<string, string>> = {
  "a restore is running": "errors:maintenance_restore",
  "a backup is running": "errors:maintenance_backup",
  "a file write is running": "errors:maintenance_file_write",
  "a settings save is running": "errors:maintenance_settings",
  "a world export or file download is running": "errors:maintenance_export",
  "the idle-world reaper is running": "errors:maintenance_reap",
  "a change of owner is running": "errors:maintenance_owner_change",
  "this server's migration or failover has not ended": "errors:maintenance_migration",
};

/** maintenanceBusyText names the operation that holds a server's world and returns null when the message does not. */
export function maintenanceBusyText(message: string, t: TFunction): string | null {
  const holder = Object.keys(HOLDER_KEYS).find((text) => message.startsWith(text));
  return holder ? t(HOLDER_KEYS[holder]) : null;
}
