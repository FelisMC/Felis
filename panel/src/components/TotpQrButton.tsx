import { useMemo, useState } from "react";
import { QrCode } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { encodeQR } from "@/lib/qr";

const QUIET_ZONE = 4;

export function TotpQrButton({ uri, secret }: { uri: string; secret: string }) {
  const { t } = useTranslation("auth");
  const [open, setOpen] = useState(false);

  const svgPath = useMemo(() => {
    if (!open || !uri) return null;
    try {
      const qr = encodeQR(uri);
      const segments: string[] = [];
      for (let r = 0; r < qr.size; r++) {
        for (let c = 0; c < qr.size; c++) {
          if (qr.modules[r][c]) {
            segments.push(`M${c + QUIET_ZONE},${r + QUIET_ZONE}h1v1h-1z`);
          }
        }
      }
      return { viewSize: qr.size + QUIET_ZONE * 2, d: segments.join("") };
    } catch {
      return null;
    }
  }, [open, uri]);

  return (
    <>
      <Button type="button" variant="outline" size="sm" onClick={() => setOpen(true)}>
        <QrCode className="mr-1 h-3.5 w-3.5" aria-hidden="true" />
        {t("setup_totp_qr_button")}
      </Button>
      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="max-w-xs">
          <DialogHeader>
            <DialogTitle>{t("setup_totp_qr_title")}</DialogTitle>
            <DialogDescription>{t("setup_totp_qr_desc")}</DialogDescription>
          </DialogHeader>
          {svgPath ? (
            <div className="mx-auto rounded-lg bg-white p-3 shadow-xs">
              <svg
                role="img"
                aria-label={t("setup_totp_qr_title")}
                viewBox={`0 0 ${svgPath.viewSize} ${svgPath.viewSize}`}
                className="h-52 w-52"
                shapeRendering="crispEdges"
              >
                <rect width={svgPath.viewSize} height={svgPath.viewSize} fill="#ffffff" />
                <path d={svgPath.d} fill="#000000" />
              </svg>
            </div>
          ) : (
            <p className="rounded-md bg-muted px-3 py-2 text-center text-xs text-muted-foreground">
              {t("setup_totp_secret_label")}
            </p>
          )}
          <code className="block break-all rounded-md bg-muted px-2.5 py-2 text-center font-mono text-xs text-foreground">
            {secret}
          </code>
        </DialogContent>
      </Dialog>
    </>
  );
}
