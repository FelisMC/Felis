import { useState } from "react";
import { KeyRound, Loader2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { CopyAddress } from "@/components/CopyAddress";
import { InlineError } from "@/components/MessageLine";
import { Callout } from "@/components/ui/callout";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { api, errorCode, humanizeError } from "@/lib/api";
import { formatAbsolute } from "@/lib/format";
import type { CollaboratorRole } from "@/lib/types";
import { CollaboratorFields } from "./CollaboratorFields";
import { isPrivateLink, setupLinkFor } from "./setupLink.utils";

interface Minted {
  link: string;
  expiresAt: string;
}

export function SetupLinkDialog({
  userId,
  username,
  needsCollaborator,
  open,
  onOpenChange,
}: {
  userId: string;
  username: string;
  /** The user cannot sign in before collaborating on a server; read when the dialog mounts. */
  needsCollaborator: boolean;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t, i18n } = useTranslation("admin");
  const [minted, setMinted] = useState<Minted | null>(null);
  const [adding, setAdding] = useState(needsCollaborator);
  const [server, setServer] = useState("");
  const [role, setRole] = useState<CollaboratorRole>("operator");
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  function close() {
    onOpenChange(false);
    setMinted(null);
    setAdding(false);
    setErr(null);
  }

  async function mint() {
    setLoading(true);
    setErr(null);
    try {
      if (adding) {
        await api.setServerCollaborator(server, userId, role);
        setAdding(false);
      }
      const res = await api.createUserSetupLink(userId);
      setMinted({ link: setupLinkFor(res, window.location), expiresAt: res.expires_at });
    } catch (e) {
      if (errorCode(e) === "team_mode_not_admitted") {
        setAdding(true);
      } else {
        setErr(humanizeError(e));
      }
    } finally {
      setLoading(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={(v) => { if (!v && !loading) close(); }}>
      <DialogContent className="sm:max-w-md" hideClose={loading}>
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <KeyRound className="h-5 w-5" />
            {t("users_setup_link_title")}
          </DialogTitle>
          <DialogDescription>{t("users_setup_link_desc", { username })}</DialogDescription>
        </DialogHeader>
        {minted ? (
          <div className="space-y-2 rounded-md border border-border/50 bg-muted/20 p-3">
            <CopyAddress address={minted.link} className="flex" />
            <p className="text-xs text-muted-foreground">
              {t("users_setup_link_expires", { time: formatAbsolute(minted.expiresAt, i18n.language) })}
            </p>
            {isPrivateLink(minted.link) && <Callout tone="warning">{t("users_setup_link_private")}</Callout>}
          </div>
        ) : (
          <>
            {adding && (
              <CollaboratorFields server={server} role={role} disabled={loading} onServerChange={setServer} onRoleChange={setRole} />
            )}
            <InlineError message={err} />
          </>
        )}
        <DialogFooter>
          {minted ? (
            <Button onClick={close}>{t("common:close_sr")}</Button>
          ) : (
            <>
              <Button variant="outline" disabled={loading} onClick={close}>{t("common:cancel")}</Button>
              <Button disabled={loading || (adding && !server)} onClick={() => void mint()} className="gap-1.5">
                {loading ? <Loader2 className="h-4 w-4 animate-spin" /> : <KeyRound className="h-4 w-4" />}
                {t(adding ? "users_setup_link_collaborator_btn" : "users_setup_link_btn")}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
