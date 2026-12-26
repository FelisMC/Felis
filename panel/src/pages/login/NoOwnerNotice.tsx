import { useState } from "react";
import { Loader2, RefreshCw } from "lucide-react";
import { useTranslation } from "react-i18next";
import { AuthLayout } from "@/components/AuthLayout";
import { Card, CardContent } from "@/components/ui/card";
import { Button } from "@/components/ui/button";
import { api, humanizeError } from "@/lib/api";
import { useConfig } from "@/lib/hooks";

export function NoOwnerNotice({ onBound }: { onBound: () => void }) {
  const { t } = useTranslation("auth");
  const setupCommand = useConfig()?.nano ? "felis nano setup" : "sudo felis setup-link";
  const [checking, setChecking] = useState(false);
  const [result, setResult] = useState<string | null>(null);

  async function recheck() {
    if (checking) return;
    setChecking(true);
    setResult(null);
    try {
      const res = await api.authOwnerStatus();
      if (res.owner_bound) {
        onBound();
        return;
      }
      setResult(t("no_owner_still_unbound"));
    } catch (err) {
      setResult(humanizeError(err));
    }
    setChecking(false);
  }

  const steps = [
    <>
      <p>{t("no_owner_step_setup")}</p>
      <code className="mt-1.5 inline-block select-all rounded bg-muted px-1.5 py-0.5 font-mono text-xs text-foreground">
        {setupCommand}
      </code>
    </>,
    <p>{t("no_owner_step_link")}</p>,
  ];

  return (
    <AuthLayout title={t("no_owner_title")} subtitle={t("no_owner_subtitle")}>
      <Card>
        <CardContent className="space-y-5 pt-6 text-sm">
          <p className="text-muted-foreground leading-relaxed">{t("no_owner_intro")}</p>
          <ol className="space-y-4">
            {steps.map((step, i) => (
              <li key={i} className="flex gap-3">
                <span
                  aria-hidden
                  className="flex h-5 w-5 shrink-0 items-center justify-center rounded-full bg-primary/10 text-[11px] font-semibold text-primary"
                >
                  {i + 1}
                </span>
                <div className="min-w-0 flex-1 leading-relaxed">{step}</div>
              </li>
            ))}
          </ol>
          <div className="space-y-2">
            <Button
              type="button"
              variant="outline"
              className="w-full justify-center gap-2 font-medium"
              onClick={() => void recheck()}
              disabled={checking}
            >
              {checking ? (
                <>
                  <Loader2 className="h-4 w-4 animate-spin" />
                  {t("no_owner_rechecking")}
                </>
              ) : (
                <>
                  <RefreshCw className="h-4 w-4 text-muted-foreground" />
                  {t("no_owner_recheck")}
                </>
              )}
            </Button>
            {result && (
              <p role="status" className="text-center text-xs text-muted-foreground leading-normal">
                {result}
              </p>
            )}
          </div>
        </CardContent>
      </Card>
    </AuthLayout>
  );
}
