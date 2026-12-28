import type { SubmitEvent } from "react";
import { Loader2, Plus, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Table, TableBody, TableEmptyRow, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import type { LuckPermsEntry } from "@/lib/types";
import { cn } from "@/lib/utils";
import { LuckPermsPermissionRow } from "./LuckPermsPermissionRow";
import { PRESET_PERMS } from "./luckperms.utils";

export function LuckPermsPermissionsCard({
  permissions,
  initialLoading,
  refreshing,
  lpUnread,
  submitting,
  permNodeInput,
  onPermNodeInputChange,
  permValueInput,
  onPermValueInputChange,
  permWorldInput,
  onPermWorldInputChange,
  onAddPermission,
  onRemovePermission,
  onRemoveTypedPermission,
}: {
  permissions: LuckPermsEntry[] | undefined;
  initialLoading: boolean;
  refreshing: boolean;
  lpUnread: boolean;
  submitting: boolean;
  permNodeInput: string;
  onPermNodeInputChange: (value: string) => void;
  permValueInput: boolean;
  onPermValueInputChange: (value: boolean) => void;
  permWorldInput: string;
  onPermWorldInputChange: (value: string) => void;
  onAddPermission: (e: SubmitEvent) => Promise<void> | void;
  onRemovePermission: (node: string, world?: string) => Promise<boolean>;
  onRemoveTypedPermission: () => Promise<void> | void;
}) {
  const { t } = useTranslation("servers");

  function renderTableBody() {
    if (!permissions || permissions.length === 0) {
      return <TableEmptyRow colSpan={4}>{t(lpUnread ? "luckperms_perms_unread" : "luckperms_no_perms")}</TableEmptyRow>;
    }
    return permissions.map((p, idx) => (
      <LuckPermsPermissionRow
        key={`${p.node}-${p.world || "global"}-${idx}`}
        entry={p}
        submitting={submitting}
        onRemove={() => void onRemovePermission(p.node, p.world)}
      />
    ));
  }

  return (
    <Card>
      <CardHeader className="shrink-0">
        <CardTitle>{t("luckperms_permissions_title")}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-4">
        {initialLoading ? (
          <div className="flex justify-center py-4">
            <Loader2 className="h-6 w-6 animate-spin text-primary" />
          </div>
        ) : (
          <div className={cn("space-y-4 transition-opacity", refreshing && "opacity-60 pointer-events-none")}>
            <div className="overflow-hidden rounded-md border border-border">
              <Table className="text-xs">
                <TableHeader>
                  <TableRow className="hover:bg-transparent">
                    <TableHead>{t("luckperms_node_column")}</TableHead>
                    <TableHead className="w-[90px] text-center">{t("luckperms_value_column")}</TableHead>
                    <TableHead className="w-[120px]">{t("luckperms_world_column")}</TableHead>
                    <TableHead className="w-[70px] text-center">{t("luckperms_actions_column")}</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>{renderTableBody()}</TableBody>
              </Table>
            </div>

            <form onSubmit={onAddPermission} className="border-t border-border/50 pt-4 space-y-4">
              <Label>{t("luckperms_perm_form_title")}</Label>
              <div className="grid grid-cols-1 sm:grid-cols-4 gap-3.5 items-start">
                <div className="sm:col-span-2 grid gap-2">
                  <Label htmlFor="lp-node-input">{t("luckperms_node")}</Label>
                  <div className="flex gap-2">
                    <Input
                      id="lp-node-input"
                      placeholder="essentials.fly"
                      value={permNodeInput}
                      onChange={(e) => onPermNodeInputChange(e.target.value)}
                      disabled={submitting}
                      autoComplete="off"
                    />
                    <Select value="" onValueChange={(v) => onPermNodeInputChange(v)} disabled={submitting}>
                      <SelectTrigger className="w-[100px] shrink-0" aria-label={t("luckperms_presets")}>
                        <span>{t("luckperms_presets")}</span>
                      </SelectTrigger>
                      <SelectContent className="border-border">
                        {PRESET_PERMS.map((p) => (
                          <SelectItem key={p} value={p}>{p}</SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                  <p className="text-[11px] text-muted-foreground">{t("luckperms_node_hint")}</p>
                </div>

                <div className="grid gap-2">
                  <Label htmlFor="lp-value-input">{t("luckperms_value")}</Label>
                  <Select value={permValueInput ? "true" : "false"} onValueChange={(v) => onPermValueInputChange(v === "true")} disabled={submitting}>
                    <SelectTrigger id="lp-value-input">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent className="border-border">
                      <SelectItem value="true">{t("luckperms_value_grant")}</SelectItem>
                      <SelectItem value="false">{t("luckperms_value_deny")}</SelectItem>
                    </SelectContent>
                  </Select>
                </div>

                <div className="grid gap-2">
                  <Label htmlFor="lp-world-input">{t("luckperms_world")}</Label>
                  <Input
                    id="lp-world-input"
                    placeholder="world"
                    value={permWorldInput}
                    onChange={(e) => onPermWorldInputChange(e.target.value)}
                    className="font-mono"
                    disabled={submitting}
                    autoComplete="off"
                  />
                </div>
              </div>

              <div className="flex flex-col sm:flex-row sm:items-center gap-3 pt-1">
                <p className="text-[11px] text-muted-foreground sm:flex-1">{t("luckperms_remove_perm_hint")}</p>
                <div className="flex gap-2">
                  <Button
                    type="submit"
                    disabled={submitting || !permNodeInput.trim()}
                    className="flex-1 sm:flex-none h-9 hover:bg-primary/90 transition-colors"
                  >
                    <Plus />
                    {t("luckperms_add_perm_btn")}
                  </Button>
                  <Button
                    type="button"
                    variant="outline"
                    onClick={() => void onRemoveTypedPermission()}
                    disabled={submitting || !permNodeInput.trim()}
                    className="flex-1 sm:flex-none h-9 hover:text-destructive transition-colors"
                  >
                    <Trash2 />
                    {t("luckperms_remove_perm_btn")}
                  </Button>
                </div>
              </div>
            </form>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
