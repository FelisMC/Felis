import type { FormEvent } from "react";
import { Loader2, Plus, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { cn } from "@/lib/utils";
import { PRESET_PERMS } from "./luckperms.utils";

interface PermissionEntry {
  node: string;
  value: boolean;
  world?: string;
}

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
  permissions: PermissionEntry[] | undefined;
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
  onAddPermission: (e: FormEvent) => Promise<void> | void;
  onRemovePermission: (node: string, world?: string, value?: boolean) => Promise<boolean>;
  onRemoveTypedPermission: () => Promise<void> | void;
}) {
  const { t } = useTranslation("servers");

  function renderTableBody() {
    if (permissions && permissions.length > 0) {
      return permissions.map((p, idx) => (
        <tr
          key={`${p.node}-${p.world || "global"}-${idx}`}
          className="border-b border-border/40 last:border-0 hover:bg-muted/20 transition-colors"
        >
          <td className="px-4 py-2.5 font-mono break-all font-medium text-foreground">{p.node}</td>
          <td className="px-4 py-2.5 text-center">
            <Badge
              variant={p.value ? "default" : "destructive"}
              className={cn(
                "text-[10px] py-0.5 px-2 font-bold font-mono tracking-wide border",
                p.value
                  ? "border-emerald-500/20 bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 hover:bg-emerald-500/15"
                  : "border-destructive/20 bg-destructive/10 text-destructive hover:bg-destructive/15",
              )}
            >
              {p.value ? "TRUE" : "FALSE"}
            </Badge>
          </td>
          <td className="px-4 py-2.5">
            {p.world ? (
              <Badge variant="outline" className="font-mono text-[10px] py-0 px-1.5 border-border bg-muted/30 text-muted-foreground">
                {p.world}
              </Badge>
            ) : (
              <span className="text-muted-foreground italic">{t("luckperms_global")}</span>
            )}
          </td>
          <td className="px-4 py-2.5 text-center">
            <Button
              variant="ghost"
              size="sm"
              disabled={submitting}
              onClick={() => void onRemovePermission(p.node, p.world, p.value)}
              aria-label={t("luckperms_remove_perm", { node: p.node })}
              title={t("luckperms_remove_perm", { node: p.node })}
              className="h-7 w-7 p-0 text-muted-foreground hover:text-destructive hover:bg-muted rounded transition-all focus:outline-none"
            >
              <Trash2 className="h-3.5 w-3.5" />
            </Button>
          </td>
        </tr>
      ));
    }
    return (
      <tr>
        {lpUnread ? (
          <td colSpan={4} className="px-4 py-10 text-center text-muted-foreground">
            {t("luckperms_perms_unread")}
          </td>
        ) : (
          <td colSpan={4} className="px-4 py-10 text-center text-muted-foreground/60 italic">
            {t("luckperms_no_perms")}
          </td>
        )}
      </tr>
    );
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
            <div className="rounded-md border border-border bg-muted/10 overflow-hidden">
              <div className="overflow-x-auto">
                <table className="w-full text-left border-collapse text-xs">
                  <thead>
                    <tr className="border-b border-border bg-muted/30 font-semibold text-muted-foreground">
                      <th className="px-4 py-3">{t("luckperms_node_column")}</th>
                      <th className="px-4 py-3 w-[90px] text-center">{t("luckperms_value_column")}</th>
                      <th className="px-4 py-3 w-[120px]">{t("luckperms_world_column")}</th>
                      <th className="px-4 py-3 w-[70px] text-center">{t("luckperms_actions_column")}</th>
                    </tr>
                  </thead>
                  <tbody>{renderTableBody()}</tbody>
                </table>
              </div>
            </div>

            <form onSubmit={onAddPermission} className="border-t border-border/50 pt-4 space-y-4">
              <Label>{t("luckperms_perm_form_title")}</Label>
              <div className="grid grid-cols-1 sm:grid-cols-4 gap-3.5">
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
                    <Plus className="h-4 w-4 mr-1" />
                    {t("luckperms_add_perm_btn")}
                  </Button>
                  <Button
                    type="button"
                    variant="outline"
                    onClick={() => void onRemoveTypedPermission()}
                    disabled={submitting || !permNodeInput.trim()}
                    className="flex-1 sm:flex-none h-9 hover:text-destructive transition-colors"
                  >
                    <Trash2 className="h-4 w-4 mr-1" />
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
