import type { ComponentProps } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "@/components/ui/button";

type Props = Omit<ComponentProps<typeof Button>, "children"> & {
  /** Seconds until the server accepts another request; see useResendCooldown. */
  seconds: number;
};

/** ResendCodeButton sends another email code once the wait is over. */
export function ResendCodeButton({ seconds, disabled, ...props }: Props) {
  const { t } = useTranslation("account");
  return (
    <Button {...props} disabled={disabled || seconds > 0}>
      {seconds > 0 ? t("email_resend_wait", { seconds }) : t("email_resend")}
    </Button>
  );
}
