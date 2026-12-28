import type { TFunction } from "i18next";

const SIZE = "[\\d.]+ (?:[KMGTPE]i)?B";
const FREE = `(?<free>${SIZE}) is (?:still )?free of (?<total>${SIZE})`;

// The Go texts a world Job ends with, the most specific first; the command that ran may put its name before them.
const FAILURES: readonly { pattern: RegExp; key: string }[] = [
  { pattern: new RegExp(`not enough free disk to restore: the world needs (?<need>${SIZE}) more and ${FREE}`), key: "backups:job_no_room_restore" },
  { pattern: new RegExp(`not enough free disk: the world is (?<need>${SIZE}) and ${FREE}`), key: "backups:job_no_room" },
  { pattern: new RegExp(`not enough free disk: only ${FREE}`), key: "backups:job_no_room_stopped" },
  { pattern: /not enough free disk/, key: "backups:job_no_room_unmeasured" },
  { pattern: /more than (?<limit>\d+) files and folders/, key: "backups:job_too_many_files" },
  { pattern: /the last restore into \S+ did not finish.* delete (?<marker>\S+) in the file manager/, key: "backups:job_half_restored" },
  { pattern: /archive corrupt/, key: "backups:job_archive_corrupt" },
  { pattern: /the job ran out of memory/, key: "backups:job_out_of_memory" },
  { pattern: /Job was active longer than specified deadline/, key: "backups:job_deadline" },
  { pattern: /Job has reached the specified backoff limit/, key: "backups:job_unexplained" },
];

/** jobFailureText translates the known reasons a backup, restore or export Job fails for and returns null for any other message. */
export function jobFailureText(message: string, t: TFunction): string | null {
  for (const { pattern, key } of FAILURES) {
    const match = pattern.exec(message);
    if (match) return t(key, { ...match.groups });
  }
  return null;
}
