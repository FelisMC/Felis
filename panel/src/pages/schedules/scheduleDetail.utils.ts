import type { TFunction } from "i18next";
import { diskRefusalText } from "@/lib/diskRefusal";
import { jobFailureText } from "@/lib/jobFailure";
import type { Schedule } from "@/lib/types";

// The fixed last_detail texts of schedulerunner.go; any other detail is shown as it came.
const DETAIL_KEYS: Record<string, string> = {
  "the server has a new owner since this schedule was saved; save it again to use it": "owner_changed",
  "the account that last saved this schedule lost access to the server; save it again to use it": "detail_author_gone",
  "the server was not running": "detail_not_running",
  "the server was already stopped": "detail_already_stopped",
  "the server was already running": "detail_already_running",
  "the server was hibernating": "detail_hibernating",
  "the server no longer exists": "detail_gone",
  "the server has no world yet": "detail_no_world",
  "the task could not be run within 10 minutes of its time": "detail_missed",
  "felis-api was not running at the scheduled time": "detail_missed_down",
  "the task was switched off before the run finished": "detail_switched_off",
  "someone started the server before the run finished": "detail_started_meanwhile",
  "someone stopped the server before the run finished": "detail_stopped_meanwhile",
  "the server or its node was busy or not ready for 2 hours": "detail_queue_timeout",
  "felis-api stopped in the middle of this run": "detail_interrupted",
  "the run points past the last step": "detail_past_last_step",
  "the console is not configured": "detail_no_console",
  "backups are not configured": "detail_no_backups",
  "the backup store is full; ask an administrator to free space": "detail_store_full",
  "the server owner's share of the backup store is full; delete one of the owner's older backups or ask an administrator for more space":
    "detail_store_share_full",
  "your share of the backup store is full; delete an old backup or ask an administrator to free space": "detail_store_share_full",
  "the server console could not be reached": "detail_console",
  "the server did not answer the command in time; the command may have run": "detail_command_unanswered",
  "the cluster is at its running-server cap": "detail_cap",
  "the server is being given up or deleted": "detail_retiring",
  "the server did not stop within 15 minutes": "detail_stop_timeout",
  "another operation kept the world busy for 15 minutes": "detail_world_busy",
  "the server failed to start": "detail_start_failed",
  "the server did not become ready in time": "detail_ready_timeout",
  "the server did not become ready within 15 minutes": "detail_ready_timeout",
  "the backup did not finish in time": "detail_backup_late",
  "the backup did not finish within 45 minutes": "detail_backup_timeout",
  "the backup Job is gone before it could be checked; see the Backups page": "detail_backup_gone",
  "the server was stopped for the backup": "detail_backup_stopped",
  "the server did not accept a command": "detail_command_rejected",
  "the backup failed:": "detail_backup_failed_unexplained",
  "the server stopped or restarted before the copy of its world was confirmed": "backups:job_dropped_server_stopped",
  "the server stopped or restarted while its world was being copied": "backups:job_dropped_server_stopped",
  "copying the world took longer than 5 minutes": "backups:job_dropped_copy_timeout",
  "it could not be confirmed that saving stayed off while the world was being copied": "backups:job_dropped_saving_resumed",
  "the server began to stop or turned saving back on while its world was being copied": "backups:job_dropped_saving_resumed",
  "node maintenance is in progress": "errors:node_operation_busy",
  "execution node is offline": "errors:node_unavailable",
  "execution node is waiting for an administrator to approve it or return it to service": "errors:node_withheld",
};
// The texts of schedulerunner.go that a reason follows.
const REASON_KEYS: readonly { prefix: string; key: string }[] = [
  { prefix: "could not start the server: ", key: "detail_not_started" },
  { prefix: "could not stop the server: ", key: "detail_not_stopped" },
  { prefix: "could not restart the server: ", key: "detail_not_restarted" },
  { prefix: "could not read the server: ", key: "detail_server_unread" },
  { prefix: "could not look up the world volume: ", key: "detail_volume_unread" },
  { prefix: "could not check what the world is used for: ", key: "detail_world_use_unread" },
  { prefix: "could not look up the server's other tasks: ", key: "detail_tasks_unread" },
  { prefix: "could not read the backup store size: ", key: "detail_store_unread" },
  { prefix: "could not start the backup: ", key: "detail_backup_not_started" },
  { prefix: "the backup failed: ", key: "detail_backup_failed" },
  { prefix: "the server was stopped for the backup; ", key: "detail_backup_not_back" },
  { prefix: "the command failed: ", key: "detail_command_failed" },
  { prefix: "unknown step ", key: "detail_unknown_step" },
  { prefix: "unknown run phase ", key: "detail_unknown_phase" },
];
const WORLD_BUSY = "the world is busy with ";
const COMMAND_REJECTED = "the server did not accept a command";
const PASSED_OVER = ["the server was hibernating", "the server was not running"];
// A run collects these texts step by step, in front of the replies of its commands (runNotes in schedule_detail.go).
const RUN_NOTES = ["the server was stopped for the backup", COMMAND_REJECTED, ...PASSED_OVER];
// A run that took the server down before it failed ends with one of these.
const RESTARTED = "; the server was started again";
const STAYED_STOPPED = "; the server stayed stopped because ";

// reasonText shows a fixed runner detail in the panel's language and any other detail as it came.
function reasonText(detail: string, t: TFunction): string {
  const explained = REASON_KEYS.find(({ prefix }) => detail.startsWith(prefix));
  if (explained) return t(explained.key, { reason: reasonText(detail.slice(explained.prefix.length), t) });
  if (detail.startsWith(WORLD_BUSY)) return t("detail_world_in_use");
  if (DETAIL_KEYS[detail]) return t(DETAIL_KEYS[detail]);
  return diskRefusalText(detail, t) ?? jobFailureText(detail, t) ?? detail;
}

function splitNotes(detail: string): { notes: string[]; replies: string } {
  const notes: string[] = [];
  let replies = detail;
  for (;;) {
    const note = RUN_NOTES.find((text) => replies === text || replies.startsWith(`${text}; `));
    if (!note) return { notes, replies };
    notes.push(note);
    replies = replies.slice(note.length).replace(/^; /, "");
  }
}

/** passedOver reports a run that did its work except for steps that the server's state ruled out. */
export function passedOver(s: Schedule): boolean {
  return s.last_result === "ok" && splitNotes(s.last_detail).notes.some((note) => PASSED_OVER.includes(note));
}

// collectedText is what a run recorded on its way; null when the detail is the reason the run ended early.
function collectedText(s: Schedule, t: TFunction): string | null {
  const { notes, replies } = splitNotes(s.last_detail);
  const unfinished = s.last_result === "missed" || (s.last_result === "skipped" && notes.length === 0);
  if (unfinished || (s.last_result === "failed" && !notes.includes(COMMAND_REJECTED))) return null;
  const texts = notes.map((note) => t(DETAIL_KEYS[note]));
  if (replies) texts.push(t("reply", { text: replies }));
  return texts.join(" ");
}

export function detailText(s: Schedule, t: TFunction): string {
  const collected = collectedText(s, t);
  if (collected !== null) return collected;
  if (s.last_detail.endsWith(RESTARTED)) {
    return `${reasonText(s.last_detail.slice(0, -RESTARTED.length), t)} ${t("detail_restarted")}`;
  }
  const [failure, reason] = s.last_detail.split(STAYED_STOPPED);
  if (!reason) return reasonText(failure, t);
  return `${reasonText(failure, t)} ${t("detail_stayed_stopped", { reason: reasonText(reason, t) })}`;
}
