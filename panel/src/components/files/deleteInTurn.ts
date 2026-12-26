import { api, errorCode } from "@/lib/api";
import { wait } from "@/lib/clock";
import { OP_POLL_MS } from "./sessionUpload";

async function deletionRunning(server: string): Promise<boolean> {
  const { ops } = await api.listServerFileOps(server);
  return (ops ?? []).some((op) => op.op === "delete" && op.state === "running");
}

/** deleteInTurn deletes path once the earlier deletions that hold a stopped server have ended; keepWaiting is asked after every refusal. */
export async function deleteInTurn(server: string, path: string, keepWaiting: () => boolean): Promise<void> {
  for (;;) {
    try {
      await api.deleteServerFile(server, path);
      return;
    } catch (e) {
      if (errorCode(e) !== "maintenance_in_progress" || !keepWaiting()) throw e;
    }
    if (!(await deletionRunning(server))) break;
    await wait(OP_POLL_MS);
  }
  // The deletion may have ended between the refusal and the look at the list.
  await api.deleteServerFile(server, path);
}
