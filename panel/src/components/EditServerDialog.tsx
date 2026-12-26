import { useState, type ReactNode } from "react";
import { Settings } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { DialogTriggerCard } from "@/components/DialogTriggerCard";
import { ServerConfigForm, type ServerConfigProps } from "@/components/ServerConfigForm";

function editDescriptionKey(systemService: boolean, mode: ServerConfigProps["mode"]): string {
  if (systemService) return "edit_system_desc";
  return mode === "admin" ? "edit_server_desc" : "edit_owner_desc";
}

/** EditServerDialog opens the server's parameters in a dialog, for pages without a settings tab of their own. */
export function EditServerDialog({ trigger, ...props }: ServerConfigProps & { trigger?: ReactNode }) {
  const { t } = useTranslation("servers");
  const { systemService = false, mode = "admin", serverName } = props;
  // Opened for one server, so moving to another closes it.
  const [openFor, setOpenFor] = useState<string | null>(null);
  const [dirty, setDirty] = useState(false);
  const [askDiscard, setAskDiscard] = useState(false);
  const open = openFor === serverName;

  function close() {
    setDirty(false);
    setAskDiscard(false);
    setOpenFor(null);
  }

  function changeOpen(next: boolean) {
    if (next) setOpenFor(serverName);
    else if (dirty) setAskDiscard(true);
    else close();
  }

  return (
    <>
      <Dialog open={open} onOpenChange={changeOpen}>
        <DialogTrigger asChild>
          {trigger ?? (
            <DialogTriggerCard
              icon={Settings}
              label={t("edit_server_title")}
              description={t(editDescriptionKey(systemService, mode))}
            />
          )}
        </DialogTrigger>
        <DialogContent className="max-h-[90vh] overflow-y-auto sm:max-w-2xl">
          <DialogHeader>
            <DialogTitle>{t("edit_server_title")}</DialogTitle>
            <DialogDescription>
              {t(systemService ? "edit_system_desc" : "edit_server_desc_long")}
            </DialogDescription>
          </DialogHeader>
          {/* Keyed by server, so each opening starts from the server's current values. */}
          {open && <ServerConfigForm key={serverName} {...props} inDialog onDirtyChange={setDirty} onDone={close} />}
        </DialogContent>
      </Dialog>
      <ConfirmDialog
        open={open && askDiscard}
        onOpenChange={setAskDiscard}
        title={t("common:unsaved_title")}
        description={t("edit_server_close_unsaved")}
        cancelLabel={t("edit_server_close_keep")}
        confirmLabel={t("edit_server_close_discard")}
        onConfirm={async () => close()}
      />
    </>
  );
}
