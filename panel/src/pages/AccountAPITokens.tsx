import { useState } from "react";
import { ClipboardCheck, KeyRound, Plus, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { CopyField } from "@/components/CopyButton";
import { Loading, ErrorState } from "@/components/States";
import { MessageLine } from "@/components/MessageLine";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { api, isNotFound } from "@/lib/api";
import { serverNow } from "@/lib/clock";
import { formatAbsolute, formatRelative } from "@/lib/format";
import { useAsync } from "@/lib/hooks";
import { useTier } from "@/lib/tier";
import type { APIToken } from "@/lib/types";
import { CreateTokenDialog } from "./account/CreateTokenDialog";

export function AccountAPITokensCard({ version }: { version: number }) {
  const { t } = useTranslation("account");
  const { isAdmin, isOwner } = useTier();
  const tokens = useAsync(() => api.listAPITokens(), [version]);
  const [creating, setCreating] = useState(false);
  const [revokeTarget, setRevokeTarget] = useState<APIToken | null>(null);
  const [message, setMessage] = useState<string | null>(null);

  const data = tokens.data;
  const list = data?.tokens ?? [];
  const limit = data?.limit;
  const full = limit !== undefined && list.filter((token) => !token.app).length >= limit;

  async function revoke(token: APIToken) {
    try {
      await api.revokeAPIToken(token.id);
    } catch (err) {
      if (!isNotFound(err)) throw err;
    } finally {
      tokens.reload();
    }
    setMessage(t("api_token_revoked", { name: token.name }));
  }

  function renderList() {
    if (tokens.loading && !data) return <Loading label={t("api_tokens_loading")} />;
    if (tokens.error && !data) return <ErrorState error={tokens.error} onRetry={tokens.reload} />;
    if (list.length === 0) return <p className="py-2 text-xs italic text-muted-foreground">{t("api_tokens_empty")}</p>;
    return (
      <ul className="divide-y rounded-md border bg-background/50">
        {list.map((token) => (
          <TokenRow
            key={token.id}
            token={token}
            onRevoke={() => {
              setMessage(null);
              setRevokeTarget(token);
            }}
          />
        ))}
      </ul>
    );
  }

  return (
    <Card>
      <CardHeader layout="row">
        <CardTitle className="flex items-center gap-2">
          <KeyRound className="h-4 w-4 text-primary" /> {t("api_tokens_title")}
        </CardTitle>
        <div className="flex flex-wrap gap-2">
          {isAdmin && (
            <Button size="sm" variant="outline" asChild>
              <Link to="/account/approvals">
                <ClipboardCheck />
                {t("approvals_title")}
              </Link>
            </Button>
          )}
          <Button
            size="sm"
            variant="outline"
            disabled={!data?.enabled || full}
            onClick={() => {
              setMessage(null);
              setCreating(true);
            }}
          >
            <Plus />
            {t("api_token_create")}
          </Button>
        </div>
      </CardHeader>
      <CardContent className="space-y-4 text-sm">
        <p className="text-muted-foreground">{t("api_tokens_desc")}</p>
        {data && !data.enabled && (
          <p className="rounded-md border bg-muted/40 p-3 text-muted-foreground">
            {t(isOwner ? "api_tokens_off_owner" : "api_tokens_off")}{" "}
            {isOwner && (
              <Link to="/admin/platform?tab=access" className="font-medium text-primary hover:underline">
                {t("open_platform_settings")}
              </Link>
            )}
          </p>
        )}
        {data?.enabled && <MCPAddress />}
        {message && <MessageLine kind="success" message={message} />}
        {renderList()}
        {full && <p className="text-xs text-muted-foreground">{t("api_tokens_limit_reached", { limit })}</p>}
      </CardContent>
      {revokeTarget && (
        <ConfirmDialog
          open
          onOpenChange={(open) => {
            if (!open) setRevokeTarget(null);
          }}
          title={t("api_token_revoke_title", { name: revokeTarget.name })}
          description={t(revokeTarget.app ? "api_token_revoke_app_desc" : "api_token_revoke_desc")}
          confirmLabel={t("api_token_revoke")}
          onConfirm={() => revoke(revokeTarget)}
        />
      )}
      {creating && (
        <CreateTokenDialog
          canCreateAdmin={data?.can_create_admin === true}
          onClose={() => {
            setCreating(false);
            tokens.reload();
          }}
        />
      )}
    </Card>
  );
}

function MCPAddress() {
  const { t, i18n } = useTranslation("account");
  const guide = `https://docs.felismc.com${i18n.language.startsWith("zh") ? "" : "/en"}/guide/mcp`;
  return (
    <div className="grid gap-2">
      <p className="text-xs font-medium leading-5">{t("mcp_address")}</p>
      <CopyField text={`${window.location.origin}/mcp`} label={t("mcp_address_copy")} />
      <p className="text-xs leading-relaxed text-muted-foreground">
        {t("mcp_address_desc")}{" "}
        <a href={guide} target="_blank" rel="noopener noreferrer" className="font-medium text-primary hover:underline">
          {t("mcp_guide")}
        </a>
      </p>
    </div>
  );
}

function TokenRow({ token, onRevoke }: { token: APIToken; onRevoke: () => void }) {
  const { t, i18n } = useTranslation("account");
  const now = serverNow();
  const locale = i18n.language;
  return (
    <li className="flex items-center justify-between gap-3 p-3">
      <div className="min-w-0 space-y-1">
        <p className="flex flex-wrap items-center gap-2 font-medium text-foreground">
          <span className="truncate" title={token.name}>
            {token.name}
          </span>
          {token.app && <Badge variant="info">{t("api_token_app_badge")}</Badge>}
          <Badge variant={token.scope === "full" ? "default" : "muted"}>{t(`key_scope_${token.scope}`)}</Badge>
          {token.admin && <Badge variant="warning">{t("api_token_admin_badge")}</Badge>}
        </p>
        <p className="break-all font-mono text-xs text-muted-foreground">{token.app ?? `${token.prefix}…`}</p>
        <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
          <span title={formatAbsolute(token.created_at, locale)}>
            {t(token.app ? "api_token_authorized" : "api_token_created", { when: formatRelative(token.created_at, now, locale) })}
          </span>
          {token.expires_at ? (
            <span title={formatAbsolute(token.expires_at, locale)}>
              {t("api_token_expires", { when: formatRelative(token.expires_at, now, locale) })}
            </span>
          ) : (
            <span>{t("api_token_no_expiry")}</span>
          )}
          {token.last_used_at ? (
            <span title={formatAbsolute(token.last_used_at, locale)}>
              {t("api_token_last_used", { when: formatRelative(token.last_used_at, now, locale) })}
            </span>
          ) : (
            <span>{t("api_token_never_used")}</span>
          )}
        </div>
      </div>
      <Button
        size="sm"
        variant="outline"
        onClick={onRevoke}
        aria-label={t("api_token_revoke_aria", { name: token.name })}
        className="shrink-0 text-muted-foreground hover:border-destructive/40 hover:bg-destructive/10 hover:text-destructive"
      >
        <Trash2 className="h-4 w-4" />
        <span className="hidden sm:inline">{t("api_token_revoke")}</span>
      </Button>
    </li>
  );
}
