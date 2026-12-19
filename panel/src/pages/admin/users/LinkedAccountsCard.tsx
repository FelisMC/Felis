import { useState } from "react";
import { Link, Loader2, Unlink } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { InlineError } from "@/components/MessageLine";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { api, humanizeError } from "@/lib/api";
import { formatAbsolute } from "@/lib/format";
import type { UserDetail } from "@/lib/types";

type LinkSource = "mojang" | "thirdparty";

export function LinkedAccountsCard({ user, onChanged }: { user: UserDetail; onChanged: () => void }) {
  const { t, i18n } = useTranslation("admin");
  const sourceLabel = (source: string) =>
    source === "mojang" || source === "thirdparty" ? t(`users_link_source_${source}`) : source;
  const accounts = user.linked_accounts ?? [];
  const [unlinking, setUnlinking] = useState<string | null>(null);
  const [unlinkDlg, setUnlinkDlg] = useState<string | null>(null);
  const [showAdd, setShowAdd] = useState(false);
  const [newUUID, setNewUUID] = useState("");
  const [newSource, setNewSource] = useState<LinkSource>("mojang");
  const [adding, setAdding] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  async function handleUnlinkConfirm() {
    if (!unlinkDlg) return;
    const mcUuid = unlinkDlg;
    setUnlinking(mcUuid);
    setErr(null);
    try {
      await api.unlinkAccount(user.id, mcUuid);
      setUnlinkDlg(null);
      onChanged();
    } catch (e) {
      setErr(humanizeError(e));
    } finally {
      setUnlinking(null);
    }
  }

  async function handleAdd(e: React.FormEvent) {
    e.preventDefault();
    if (!newUUID.trim()) return;
    setAdding(true);
    setErr(null);
    try {
      await api.linkAccount(user.id, newUUID.trim(), newSource);
      setNewUUID("");
      setShowAdd(false);
      onChanged();
    } catch (e) {
      setErr(humanizeError(e));
    } finally {
      setAdding(false);
    }
  }

  return (
    <>
      <Card>
        <CardHeader className="flex flex-row flex-wrap items-center justify-between">
          <CardTitle>
            {t("users_linked_accounts")} ({accounts.length})
          </CardTitle>
          <Button variant="outline" size="sm" onClick={() => setShowAdd(!showAdd)}>
            <Link />
            {showAdd ? t("common:cancel") : t("users_link_add")}
          </Button>
        </CardHeader>
        <CardContent className="space-y-3">
          {showAdd && (
            <form onSubmit={handleAdd} className="space-y-3 rounded-md border border-border/50 bg-muted/20 p-3">
              <div className="flex gap-2">
                <div className="flex-1 space-y-2">
                  <Label htmlFor="user-detail-uuid">{t("users_link_uuid")}</Label>
                  <Input
                    id="user-detail-uuid"
                    value={newUUID}
                    onChange={(e) => setNewUUID(e.target.value)}
                    placeholder="xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx"
                    className="font-mono"
                  />
                </div>
                <div className="w-28 space-y-2">
                  <Label htmlFor="user-detail-link-source">{t("users_link_source")}</Label>
                  <Select value={newSource} onValueChange={(v) => setNewSource(v as LinkSource)}>
                    <SelectTrigger id="user-detail-link-source">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="mojang">{t("users_link_source_mojang")}</SelectItem>
                      <SelectItem value="thirdparty">{t("users_link_source_thirdparty")}</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
              </div>
              <InlineError message={err} className="text-xs" />
              <Button type="submit" loading={adding} disabled={!newUUID.trim()}>
                {!adding && <Link />}
                {t("users_link_confirm")}
              </Button>
            </form>
          )}

          {accounts.length === 0 ? (
            <p className="text-sm text-muted-foreground">{t("users_no_linked")}</p>
          ) : (
            <div className="space-y-2">
              {accounts.map((acc) => (
                <div
                  key={acc.mc_uuid}
                  className="flex items-center justify-between rounded-md border border-border/50 bg-muted/20 pl-3 pr-1 py-2 text-sm"
                >
                  <div className="min-w-0 flex-1">
                    <span className="font-mono text-xs truncate block">{acc.mc_uuid}</span>
                    <div className="mt-0.5 text-xs text-muted-foreground">
                      {sourceLabel(acc.auth_source)} &middot; {formatAbsolute(acc.verified_at, i18n.language)}
                      {!acc.confirmed && (
                        <span
                          className="ml-2 rounded bg-amber-500/15 px-1.5 py-0.5 text-amber-800 dark:text-amber-200"
                          title={t("users_link_unconfirmed_hint")}
                        >
                          {t("users_link_unconfirmed")}
                        </span>
                      )}
                    </div>
                  </div>
                  <Button
                    variant="outline"
                    size="icon-sm"
                    className="mr-0.5 shrink-0 text-muted-foreground hover:text-destructive"
                    disabled={unlinking === acc.mc_uuid}
                    onClick={() => setUnlinkDlg(acc.mc_uuid)}
                    aria-label={t("users_unlink_tooltip")}
                    title={t("users_unlink_tooltip")}
                  >
                    {unlinking === acc.mc_uuid ? <Loader2 className="animate-spin" /> : <Unlink />}
                  </Button>
                </div>
              ))}
            </div>
          )}
        </CardContent>
      </Card>

      <Dialog open={!!unlinkDlg} onOpenChange={() => setUnlinkDlg(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{t("users_unlink_dlg_title")}</DialogTitle>
            <DialogDescription>{t("users_unlink_dlg_desc")}</DialogDescription>
          </DialogHeader>
          <ConfirmFooter
            onCancel={() => setUnlinkDlg(null)}
            onConfirm={handleUnlinkConfirm}
            cancelLabel={t("common:cancel")}
            confirmLabel={t("users_unlink_btn")}
          />
        </DialogContent>
      </Dialog>
    </>
  );
}
