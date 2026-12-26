import i18next from "i18next";
import { humanizeError } from "@/lib/api";
import { formatBytes } from "@/lib/format";
import type { FileOp, FileOpError } from "@/lib/types";

export function opErrorText(op: FileOp["op"], e: FileOpError): string {
  const t = i18next.getFixedT(null, "files");
  const entry = e.entry ?? "";
  switch (e.code) {
    case "rollback_incomplete":
      return t("rollback_incomplete");
    case "file_exists":
      if (op === "upload") return t("op_upload_exists");
      return t(op === "unzip" ? "op_unzip_conflicts" : "op_task_conflicts", {
        count: e.conflict_count ?? e.conflicts?.length ?? 0,
      });
    // A full volume leaves avail out of the error, because the Job omits a zero.
    case "volume_full":
      return e.need !== undefined
        ? t("op_volume_full", { need: formatBytes(e.need), avail: formatBytes(e.avail ?? 0) })
        : humanizeError({ status: 0, code: e.code, message: e.message });
    case "archive_invalid":
      return entry ? t("archive_invalid_entry", { entry }) : t("archive_invalid");
    case "archive_encrypted":
      return t("archive_encrypted");
    case "archive_unsafe":
    case "archive_symlink":
    case "type_conflict":
      return t(e.code, { entry });
    // The Job's reason is in the message; only a deadline and a memory kill get their own words.
    case "job_failed":
      if (op === "delete") return t("op_delete_interrupted");
      if (e.message.includes("OOMKilled")) return op === "unzip" ? t("job_out_of_memory_unzip") : t("job_out_of_memory");
      return e.message.includes("DeadlineExceeded") ? t("job_timed_out") : t("job_failed");
    case "unauthorized":
      return t("op_session_ended");
    case "forbidden":
      return humanizeError({ status: 403, code: e.code, message: e.message });
    default:
      return humanizeError({ status: 0, code: e.code, message: e.message });
  }
}
