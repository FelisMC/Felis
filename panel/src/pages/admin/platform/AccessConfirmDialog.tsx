import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { domainConfirmKeys, type AccessMode, type ConsoleMove } from "./hostConfig.utils";

interface Props {
  /** What is being confirmed; null keeps the dialog closed. */
  kind: "connection" | "domain" | null;
  onClose: () => void;
  onConfirm: () => Promise<void>;
  domain: string;
  firstDomain: boolean;
  from: AccessMode;
  to: AccessMode;
  hostsUnchanged: boolean;
  move: ConsoleMove | null;
  /** Shown with a move, for what only one of the forms knows. */
  moveNote?: string;
}

export function AccessConfirmDialog({ kind, onClose, onConfirm, domain, firstDomain, from, to, hostsUnchanged, move, moveNote }: Props) {
  const { t } = useTranslation("admin");
  const domainKeys = domainConfirmKeys(firstDomain);
  const setsDomain = kind === "domain";
  const switched = !setsDomain && from !== to;
  // The proxy restarts when the console names or the port in its panel links change.
  const restartsProxy = setsDomain || !hostsUnchanged || (from === "local") !== (to === "local");
  const notes = [
    restartsProxy && t("proxy_restart_note"),
    setsDomain && t("domain_ip_note"),
    switched && to === "cloudflare" && t("access_confirm_tunnel"),
    switched && to === "local" && t("access_confirm_local"),
    switched && to === "local" && t("access_confirm_local_dns"),
    move && t("console_move_note", { host: move.address }),
    move && moveNote,
    move?.opensPort && t("console_move_port", { port: move.opensPort }),
  ].filter((note): note is string => !!note);
  return (
    <ConfirmDialog
      open={kind !== null}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={t(setsDomain ? domainKeys.title : "access_confirm_title")}
      description={setsDomain ? t(domainKeys.body, { domain }) : t("access_confirm")}
      confirmLabel={t(setsDomain ? domainKeys.action : "access_apply")}
      onConfirm={onConfirm}
    >
      {notes.length > 0 && (
        <ul className="list-disc space-y-1 pl-5 text-sm">
          {notes.map((note) => <li key={note}>{note}</li>)}
        </ul>
      )}
    </ConfirmDialog>
  );
}
