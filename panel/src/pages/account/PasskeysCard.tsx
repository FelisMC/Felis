import { useRef, useState, type FormEvent } from "react";
import { Fingerprint, KeyRound, Trash2 } from "lucide-react";
import { useTranslation } from "react-i18next";
import { ConfirmFooter } from "@/components/ConfirmFooter";
import { InlineError, MessageLine } from "@/components/MessageLine";
import { isReauthCancelled, isReauthRequired, type useReauth } from "@/components/ReauthDialog";
import { ErrorState, Loading } from "@/components/States";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api, clientError, humanizeError } from "@/lib/api";
import { formatAbsolute } from "@/lib/format";
import type { useAsync } from "@/lib/hooks";
import type { PasskeyCredential } from "@/lib/types";
import { base64urlToBytes, bytesToBase64url } from "@/lib/utils";

export function PasskeysCard({
  passkeys,
  credentials,
  keepLastPasskey,
  reauth,
  onSessionsInvalidated,
}: {
  passkeys: ReturnType<typeof useAsync<{ credentials: PasskeyCredential[] }>>;
  credentials: PasskeyCredential[];
  keepLastPasskey: boolean;
  reauth: ReturnType<typeof useReauth>;
  onSessionsInvalidated: () => void;
}) {
  const { t, i18n } = useTranslation("account");
  const [passkeyNickname, setPasskeyNickname] = useState("");
  const [registeringPasskey, setRegisteringPasskey] = useState(false);
  const [passkeyError, setPasskeyError] = useState<string | null>(null);
  const [passkeyNotice, setPasskeyNotice] = useState<string | null>(null);
  const [registerDialogOpen, setRegisterDialogOpen] = useState(false);
  const [pendingDelete, setPendingDelete] = useState<PasskeyCredential | null>(null);
  const [deletingPasskey, setDeletingPasskey] = useState(false);
  const [deleteError, setDeleteError] = useState<string | null>(null);
  const abortControllerRef = useRef<AbortController | null>(null);

  function cancelRegistration() {
    if (abortControllerRef.current) {
      abortControllerRef.current.abort();
    }
    setRegisterDialogOpen(false);
    setPasskeyNickname("");
    setPasskeyError(null);
    setPasskeyNotice(null);
    setRegisteringPasskey(false);
  }

  async function handleRegisterPasskey(e: FormEvent) {
    e.preventDefault();
    const name = passkeyNickname.trim();
    if (!name || registeringPasskey) return;
    setRegisteringPasskey(true);
    setPasskeyError(null);
    setPasskeyNotice(null);

    const controller = new AbortController();
    abortControllerRef.current = controller;

    try {
      let options;
      try {
        options = await api.passkeyRegisterBegin();
      } catch (err) {
        if (!isReauthRequired(err)) throw err;
        // Confirmation consumes the user activation token required by credentials.create.
        if (await reauth.confirm()) setPasskeyNotice(t("reauth_done_continue"));
        return;
      }
      const publicKey: PublicKeyCredentialCreationOptions = {
        ...options,
        challenge: base64urlToBytes(options.challenge),
        user: { ...options.user, id: base64urlToBytes(options.user.id) },
        excludeCredentials: options.excludeCredentials?.map((cred: { id: string } & Record<string, unknown>) => ({
          ...cred,
          id: base64urlToBytes(cred.id),
        })),
      };

      const credential = (await navigator.credentials.create({
        publicKey,
        signal: controller.signal,
      })) as PublicKeyCredential;

      if (!credential) {
        throw clientError("passkey_no_credential");
      }

      const response = credential.response as AuthenticatorAttestationResponse;
      const attestation = {
        id: credential.id,
        rawId: bytesToBase64url(credential.rawId),
        type: credential.type,
        response: {
          clientDataJSON: bytesToBase64url(response.clientDataJSON),
          attestationObject: bytesToBase64url(response.attestationObject),
          transports: typeof response.getTransports === "function" ? response.getTransports() : [],
        },
      };

      await api.passkeyRegisterFinish(name, attestation);
      await passkeys.reload();
      setRegisterDialogOpen(false);
      setPasskeyNickname("");
    } catch (err) {
      const errObj = err as { name?: string };
      const refused = errObj?.name === "NotAllowedError" || errObj?.name === "SecurityError";
      setPasskeyError(refused ? t("passkey_refused") : humanizeError(err));
    } finally {
      setRegisteringPasskey(false);
      abortControllerRef.current = null;
    }
  }

  async function confirmDeletePasskey() {
    if (!pendingDelete || deletingPasskey) return;
    setDeletingPasskey(true);
    setDeleteError(null);
    try {
      await reauth.guard(() => api.passkeyDelete(pendingDelete.id));
      setPendingDelete(null);
      onSessionsInvalidated();
      await passkeys.reload();
    } catch (err) {
      if (isReauthCancelled(err)) return;
      void passkeys.reload();
      if ((err as { code?: string }).code === "not_found") {
        setPendingDelete(null);
      } else {
        setDeleteError(humanizeError(err));
      }
    } finally {
      setDeletingPasskey(false);
    }
  }

  return (
    <Card>
      <CardHeader className="flex flex-row flex-wrap items-center justify-between">
        <CardTitle className="flex items-center gap-2">
          <Fingerprint className="h-4 w-4 text-primary" /> {t("passkeys")}
        </CardTitle>
        <Dialog
          open={registerDialogOpen}
          onOpenChange={(open) => {
            if (!open) cancelRegistration();
            else setRegisterDialogOpen(true);
          }}
        >
          <DialogTrigger asChild>
            <Button size="sm" variant="outline">
              <Fingerprint />
              {t("add_passkey")}
            </Button>
          </DialogTrigger>
          <DialogContent hideClose={registeringPasskey}>
            <form onSubmit={handleRegisterPasskey}>
              <DialogHeader>
                <DialogTitle>{t("add_passkey")}</DialogTitle>
                <DialogDescription>{t("passkeys_desc")}</DialogDescription>
              </DialogHeader>
              <div className="grid gap-4 py-4">
                <div className="grid gap-2">
                  <Label htmlFor="pk-name">{t("passkey_name")}</Label>
                  <Input
                    id="pk-name"
                    placeholder={t("passkey_name_placeholder")}
                    value={passkeyNickname}
                    onChange={(e) => setPasskeyNickname(e.target.value)}
                    disabled={registeringPasskey}
                    required
                  />
                </div>
                {passkeyNotice && <MessageLine kind="success" message={passkeyNotice} />}
                <InlineError message={passkeyError} />
              </div>
              <DialogFooter>
                <Button type="button" variant="outline" onClick={cancelRegistration} disabled={registeringPasskey}>
                  {t("common:cancel")}
                </Button>
                <Button type="submit" disabled={registeringPasskey || !passkeyNickname.trim()}>
                  {registeringPasskey ? t("registering_passkey") : t("continue_btn")}
                </Button>
              </DialogFooter>
            </form>
          </DialogContent>
        </Dialog>
      </CardHeader>
      <CardContent className="text-sm space-y-4">
        <p className="text-muted-foreground">{t("passkeys_desc")}</p>
        {(() => {
          if (passkeys.loading && !passkeys.data) {
            return <Loading label={t("loading_passkeys")} />;
          }
          if (passkeys.error) {
            return <ErrorState error={passkeys.error} onRetry={passkeys.reload} />;
          }
          if (credentials.length === 0) {
            return <p className="text-xs text-muted-foreground py-2 italic">{t("no_passkeys")}</p>;
          }
          return (
            <>
              <ul className="border rounded-md divide-y bg-background/50">
                {credentials.map((cred) => (
                  <li key={cred.id} className="flex items-center justify-between gap-3 p-3">
                    <div className="min-w-0 space-y-1">
                      <p className="font-medium text-foreground flex items-center gap-1.5">
                        <KeyRound className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
                        <span className="truncate">{cred.name}</span>
                      </p>
                      <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
                        <span>
                          {t("created_at")}
                          {formatAbsolute(cred.created_at, i18n.language)}
                        </span>
                        <span>
                          {t("last_used")}
                          {cred.last_used_at ? formatAbsolute(cred.last_used_at, i18n.language) : t("never")}
                        </span>
                      </div>
                    </div>
                    <Button
                      size="icon"
                      variant="ghost"
                      onClick={() => {
                        setDeleteError(null);
                        setPendingDelete(cred);
                      }}
                      disabled={keepLastPasskey}
                      aria-label={t("passkey_delete_aria", { name: cred.name })}
                      title={keepLastPasskey ? t("passkey_last_hint") : t("passkey_delete_aria", { name: cred.name })}
                      className="shrink-0 text-muted-foreground hover:text-destructive"
                    >
                      <Trash2 className="h-4 w-4" />
                    </Button>
                  </li>
                ))}
              </ul>
              {keepLastPasskey && <p className="text-xs text-muted-foreground">{t("passkey_last_hint")}</p>}
            </>
          );
        })()}
        <Dialog
          open={pendingDelete !== null}
          onOpenChange={(open) => {
            if (!open && !deletingPasskey) setPendingDelete(null);
          }}
        >
          <DialogContent hideClose={deletingPasskey}>
            <DialogHeader>
              <DialogTitle>{t("passkey_delete_title")}</DialogTitle>
              <DialogDescription>
                {pendingDelete &&
                  t("passkey_delete_desc", {
                    name: pendingDelete.name,
                    created: formatAbsolute(pendingDelete.created_at, i18n.language),
                  })}
              </DialogDescription>
            </DialogHeader>
            {deleteError && <MessageLine kind="error" message={deleteError} />}
            <ConfirmFooter
              onCancel={() => setPendingDelete(null)}
              onConfirm={() => void confirmDeletePasskey()}
              loading={deletingPasskey}
              disabled={deletingPasskey || keepLastPasskey}
              cancelLabel={t("common:cancel")}
              confirmLabel={t("passkey_delete_confirm")}
            />
          </DialogContent>
        </Dialog>
      </CardContent>
    </Card>
  );
}
