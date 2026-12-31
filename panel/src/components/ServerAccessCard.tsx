import { useState } from "react";
import type { TFunction } from "i18next";
import { Loader2, Plus, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { accountLabel } from "@/components/assign.utils";
import { InlineError, MessageLine } from "@/components/MessageLine";
import { RoleBadge } from "@/components/RoleBadge";
import { SettingRow, SettingsSection } from "@/components/server-config/SettingsLayout";
import { ErrorState, Loading } from "@/components/States";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { api, humanizeError } from "@/lib/api";
import { useCapabilities } from "@/lib/features";
import { useAsync, useSearchDebounce, type ActionMessage } from "@/lib/hooks";
import type { CollaboratorCandidate, CollaboratorRole, ServerCollaborator } from "@/lib/types";

interface ServerAccessCardProps {
  serverName: string;
  /** Only administrators work with programs, so they have no collaborators. */
  isProgram: boolean;
  isProtected: boolean;
  isOwner: boolean;
  onProtectionChanged: () => void;
}

type MessageScope = "protection" | "collaborators";

function candidateLabel(c: CollaboratorCandidate, t: TFunction): string {
  const name = accountLabel(c, t);
  return c.email ? `${name} · ${c.email}` : name;
}

/** Manages protected-server status (Owner) and per-server collaborators (Owner/Admin). */
export function ServerAccessCard({
  serverName,
  isProgram,
  isProtected,
  isOwner,
  onProtectionChanged,
}: ServerAccessCardProps) {
  const { t } = useTranslation("servers");
  const { isCommunityMode } = useCapabilities();
  const [search, setSearch] = useState("");
  const [debounced, setDebounced] = useState("");
  useSearchDebounce(search.trim(), debounced, setDebounced);
  const query = useAsync(
    () => (isProgram ? Promise.resolve(null) : api.listServerCollaborators(serverName, debounced)),
    [isProgram, serverName, debounced],
    { keepPrevious: true },
  );
  const data = query.data?.server === serverName ? query.data : null;

  const [toggling, setToggling] = useState(false);
  const [selectedUserId, setSelectedUserId] = useState("");
  const [selectedRole, setSelectedRole] = useState<CollaboratorRole>("operator");
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [message, setMessage] = useState<(ActionMessage & { scope: MessageScope }) | null>(null);

  const collaborators = data?.collaborators ?? [];
  const available = data?.candidates ?? [];
  const hasCandidates = available.length > 0 || search.trim() !== "" || debounced !== "";
  const activeUserId = available.some((c) => c.id === selectedUserId) ? selectedUserId : "";

  async function handleToggleProtected(next: boolean) {
    if (!isOwner || toggling) return;
    setToggling(true);
    setMessage(null);
    try {
      await api.setServerProtection(serverName, next);
      setMessage({
        scope: "protection",
        kind: "success",
        text: t(next ? "protected_enabled_success" : "protected_disabled_success"),
      });
      onProtectionChanged();
      query.reload();
    } catch (e) {
      setMessage({ scope: "protection", kind: "error", text: humanizeError(e) });
    } finally {
      setToggling(false);
    }
  }

  async function handleAdd() {
    const picked = available.find((c) => c.id === activeUserId);
    if (!picked || busyKey) return;
    setBusyKey("add");
    setMessage(null);
    try {
      await api.setServerCollaborator(serverName, picked.id, selectedRole);
      setSelectedUserId("");
      setSearch("");
      setDebounced("");
      setMessage({ scope: "collaborators", kind: "success", text: t("collaborator_saved", { name: accountLabel(picked, t) }) });
      query.reload();
    } catch (e) {
      setMessage({ scope: "collaborators", kind: "error", text: humanizeError(e) });
    } finally {
      setBusyKey(null);
    }
  }

  async function handleRoleChange(c: ServerCollaborator, role: CollaboratorRole) {
    if (role === c.role || busyKey) return;
    setBusyKey(c.user_id);
    setMessage(null);
    try {
      await api.setServerCollaborator(serverName, c.user_id, role, c.role);
      setMessage({ scope: "collaborators", kind: "success", text: t("collaborator_saved", { name: accountLabel(c, t) }) });
    } catch (e) {
      setMessage({ scope: "collaborators", kind: "error", text: humanizeError(e) });
    } finally {
      setBusyKey(null);
      query.reload();
    }
  }

  async function handleRemove(c: ServerCollaborator) {
    if (busyKey) return;
    setBusyKey(c.user_id);
    setMessage(null);
    try {
      await api.removeServerCollaborator(serverName, c.user_id);
      setMessage({ scope: "collaborators", kind: "success", text: t("collaborator_removed", { name: accountLabel(c, t) }) });
    } catch (e) {
      setMessage({ scope: "collaborators", kind: "error", text: humanizeError(e) });
    } finally {
      setBusyKey(null);
      query.reload();
    }
  }

  function renderCollaboratorContent() {
    if (query.error && !data) return <ErrorState error={query.error} onRetry={query.reload} />;
    if (!data) return <Loading />;
    return (
      <>
        {!hasCandidates && collaborators.length === 0 && (
          <p className="text-xs text-muted-foreground">{t("collaborator_no_candidates")}</p>
        )}
        {hasCandidates && <div className="grid gap-2 sm:grid-cols-[1fr_1fr_9rem_auto]">
          <Input
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder={t("collaborator_search_placeholder")}
            aria-label={t("collaborator_search_placeholder")}
            disabled={busyKey !== null}
          />
          <Select value={activeUserId} onValueChange={setSelectedUserId} disabled={busyKey !== null || available.length === 0}>
            <SelectTrigger aria-label={t("collaborator_select_placeholder")}>
              <SelectValue placeholder={t(available.length > 0 ? "collaborator_select_placeholder" : "collaborator_no_match")} />
            </SelectTrigger>
            <SelectContent>
              {available.map((c) => (
                <SelectItem key={c.id} value={c.id}>
                  {candidateLabel(c, t)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Select
            value={selectedRole}
            onValueChange={(v) => setSelectedRole(v as CollaboratorRole)}
            disabled={busyKey !== null}
          >
            <SelectTrigger aria-label={t("collaborator_role_label")}>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="operator">{t("collaborator_role_operator")}</SelectItem>
              <SelectItem value="manager">{t("collaborator_role_manager")}</SelectItem>
            </SelectContent>
          </Select>
          <Button
            type="button"
            size="sm"
            disabled={!activeUserId || busyKey !== null}
            onClick={() => void handleAdd()}
          >
            {busyKey === "add" ? <Loader2 className="animate-spin" /> : <Plus />}
            {t("collaborator_add")}
          </Button>
        </div>}
        {data.more_candidates && (
          <p className="text-xs text-muted-foreground">{t("collaborator_more_candidates", { shown: available.length })}</p>
        )}
        {query.error && <InlineError message={humanizeError(query.error)} />}

        {collaborators.length === 0 && hasCandidates && <p className="text-xs text-muted-foreground">{t("collaborator_empty")}</p>}
        {collaborators.length > 0 && (
          <ul className="divide-y divide-border rounded-lg border border-border">
            {collaborators.map((c) => {
              const rowBusy = busyKey === c.user_id;
              const name = accountLabel(c, t);
              return (
                <li
                  key={c.user_id}
                  className="flex flex-wrap items-center justify-between gap-2 px-3 py-2"
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="truncate text-sm font-medium text-foreground">{name}</span>
                      <RoleBadge role={c.user_role} />
                    </div>
                    {c.email && (
                      <p className="truncate text-xs text-muted-foreground">{c.email}</p>
                    )}
                  </div>
                  <div className="flex items-center gap-2">
                    <Select
                      value={c.role}
                      onValueChange={(v) => void handleRoleChange(c, v as CollaboratorRole)}
                      disabled={busyKey !== null}
                    >
                      <SelectTrigger
                        className="w-32"
                        aria-label={t("collaborator_role_for", { name })}
                      >
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="operator">{t("collaborator_role_operator")}</SelectItem>
                        <SelectItem value="manager">{t("collaborator_role_manager")}</SelectItem>
                      </SelectContent>
                    </Select>
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      disabled={busyKey !== null}
                      onClick={() => void handleRemove(c)}
                      aria-label={t("collaborator_remove_aria", { name })}
                    >
                      {rowBusy ? <Loader2 className="animate-spin" /> : <Trash2 />}
                      <span className="sr-only sm:not-sr-only">{t("collaborator_remove")}</span>
                    </Button>
                  </div>
                </li>
              );
            })}
          </ul>
        )}
      </>
    );
  }

  const messageFor = (scope: MessageScope) =>
    message?.scope === scope && <MessageLine kind={message.kind} message={message.text} />;

  return (
    <SettingsSection title={t("access_card_title")}>
      {isOwner && (
        <SettingRow
          label={t("protected_toggle_label")}
          htmlFor="server-protected-toggle"
          hint={<div className="space-y-2"><p>{t("protected_toggle_hint")}</p>{messageFor("protection")}</div>}
        >
          <div className="flex lg:justify-end">
            <Switch
              id="server-protected-toggle"
              checked={isProtected}
              disabled={toggling}
              onCheckedChange={(checked) => void handleToggleProtected(checked)}
            />
          </div>
        </SettingRow>
      )}
      {!isProgram && (
        <SettingRow
          block
          label={t("collaborators_section_title")}
          hint={<>
            <p>{t("collaborators_section_hint")}</p>
            <p>{t(isCommunityMode ? "collaborator_account_hint_community" : "collaborator_account_hint_team")}</p>
            <p>{t("collaborator_role_operator_hint")}</p>
            <p>{t("collaborator_role_manager_hint")}</p>
          </>}
        >
          <div className="grid gap-3 pt-1">
            {renderCollaboratorContent()}
            {messageFor("collaborators")}
          </div>
        </SettingRow>
      )}
    </SettingsSection>
  );
}
