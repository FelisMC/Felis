import { Loader2, Plus, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger } from "@/components/ui/select";
import { cn } from "@/lib/utils";
import { PRESET_GROUPS } from "./luckperms.utils";

export function LuckPermsGroupsCard({
  groups,
  defaultKept,
  initialLoading,
  refreshing,
  lpUnread,
  submitting,
  groupNameInput,
  onGroupNameInputChange,
  onAddGroup,
  onRemoveGroup,
}: {
  groups: string[] | undefined;
  /** True when default is the only group, which LuckPerms adds back after a removal. */
  defaultKept: boolean;
  initialLoading: boolean;
  refreshing: boolean;
  lpUnread: boolean;
  submitting: boolean;
  groupNameInput: string;
  onGroupNameInputChange: (value: string) => void;
  onAddGroup: (groupName: string) => Promise<boolean>;
  onRemoveGroup: (groupName: string) => Promise<boolean>;
}) {
  const { t } = useTranslation("servers");

  function renderParentGroups() {
    if (groups && groups.length > 0) {
      return groups.map((group) => (
        <Badge
          key={group}
          variant="muted"
          title={defaultKept ? t("luckperms_default_kept") : undefined}
          className={cn(
            "font-mono text-xs py-1.5 pl-3 pr-2 gap-1.5 flex items-center",
            "border border-border/80 bg-muted/40 text-foreground hover:bg-muted",
            defaultKept && "pr-3",
          )}
        >
          {group}
          {!defaultKept && (
            <button
              type="button"
              onClick={() => void onRemoveGroup(group)}
              disabled={submitting}
              aria-label={t("luckperms_remove_group", { group })}
              title={t("luckperms_remove_group", { group })}
              className={cn(
                "rounded p-0.5 text-muted-foreground transition-colors hover:bg-muted hover:text-destructive",
                "focus-visible:outline-hidden focus-visible:ring-2 focus-visible:ring-ring/40",
              )}
            >
              <Trash2 className="h-3.5 w-3.5" />
            </button>
          )}
        </Badge>
      ));
    }
    if (lpUnread) {
      return <p className="text-xs text-muted-foreground py-1">{t("luckperms_groups_unread")}</p>;
    }
    return <p className="text-xs text-muted-foreground/60 italic py-1">{t("luckperms_no_parent_groups")}</p>;
  }

  return (
    <Card>
      <CardHeader className="shrink-0">
        <CardTitle>{t("luckperms_groups_title")}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-4">
        {initialLoading ? (
          <div className="flex justify-center py-4">
            <Loader2 className="h-6 w-6 animate-spin text-primary" />
          </div>
        ) : (
          <div className={cn("space-y-4 transition-opacity", refreshing && "opacity-60 pointer-events-none")}>
            <div className="flex flex-wrap gap-1.5">{renderParentGroups()}</div>

            <div className="border-t border-border/50 pt-4 flex flex-col sm:flex-row gap-3 items-end">
              <div className="grid gap-2 flex-1 w-full">
                <Label htmlFor="lp-group-name">{t("luckperms_group_name")}</Label>
                <div className="flex gap-2">
                  <Input
                    id="lp-group-name"
                    placeholder={t("luckperms_custom_group_placeholder")}
                    value={groupNameInput}
                    onChange={(e) => onGroupNameInputChange(e.target.value)}
                    disabled={submitting}
                  />
                  <Select value="" onValueChange={(v) => onGroupNameInputChange(v)} disabled={submitting}>
                    <SelectTrigger className="w-[120px]" aria-label={t("luckperms_presets")}>
                      <span>{t("luckperms_presets")}</span>
                    </SelectTrigger>
                    <SelectContent className="border-border">
                      {PRESET_GROUPS.map((g) => (
                        <SelectItem key={g} value={g}>{g}</SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>
              </div>
              <div className="flex gap-2 w-full sm:w-auto">
                <Button
                  size="sm"
                  onClick={async () => {
                    const val = groupNameInput.trim();
                    if (val && (await onAddGroup(val))) {
                      onGroupNameInputChange("");
                    }
                  }}
                  disabled={submitting || !groupNameInput.trim()}
                  className="h-9 px-4 shrink-0 flex-1 sm:flex-none"
                >
                  <Plus />
                  {t("luckperms_add_group_btn")}
                </Button>
                <Button
                  size="sm"
                  variant="outline"
                  onClick={async () => {
                    const val = groupNameInput.trim();
                    if (val && (await onRemoveGroup(val))) {
                      onGroupNameInputChange("");
                    }
                  }}
                  disabled={submitting || !groupNameInput.trim()}
                  className="h-9 px-4 shrink-0 flex-1 sm:flex-none hover:text-destructive"
                >
                  <Trash2 />
                  {t("luckperms_remove_group_btn")}
                </Button>
              </div>
            </div>
            <p className="-mt-2 text-[11px] text-muted-foreground">{t("luckperms_group_hint")}</p>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
