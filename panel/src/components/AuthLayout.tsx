import { type ReactNode, useEffect } from "react";
import { useTranslation } from "react-i18next";
import { ConfigBanner } from "@/components/RuntimeStatus";
import { BrandLogo } from "@/components/BrandLogo";
import { PoweredBy } from "@/components/PoweredBy";
import { useBranding } from "@/lib/branding";
import { cn } from "@/lib/utils";

export function AuthLayout({
  title,
  subtitle,
  children,
}: {
  title: string;
  subtitle?: string;
  children: ReactNode;
}) {
  const { i18n } = useTranslation("common");
  const { name, notice, background } = useBranding();

  useEffect(() => {
    document.documentElement.lang = i18n.language;
    document.title = title === name ? name : `${title} · ${name}`;
  }, [name, i18n.language, title]);

  return (
    <div className="relative flex min-h-screen flex-col bg-background px-4 py-12">
      {background && (
        <img
          src={background}
          alt=""
          aria-hidden="true"
          className="pointer-events-none fixed inset-0 h-full w-full object-cover"
        />
      )}
      <div className="relative flex flex-1 items-center justify-center">
        <div
          className={cn(
            "w-full max-w-md space-y-6 animate-fade-up",
            background && "rounded-xl border border-border/75 bg-background/92 p-6 shadow-xl backdrop-blur-md",
          )}
        >
          <ConfigBanner className="rounded-lg border" />
          <div className="flex flex-col items-center space-y-2 text-center">
            <span className="inline-flex items-center justify-center overflow-hidden rounded-xl border border-border/80 bg-white p-1 shadow-sm">
              <BrandLogo size={36} />
            </span>
            <h1 className="text-2xl font-semibold tracking-tight">{title}</h1>
            {subtitle && <p className="text-sm text-muted-foreground">{subtitle}</p>}
          </div>
          {notice && (
            <p className="whitespace-pre-wrap break-words rounded-lg border border-border bg-card px-4 py-3 text-xs leading-relaxed text-muted-foreground">
              {notice}
            </p>
          )}
          {children}
        </div>
      </div>
      <div className="relative mt-8 flex justify-center">
        <PoweredBy
          className={
            background ? "rounded-full bg-background/75 px-3 py-1 backdrop-blur-sm" : undefined
          }
        />
      </div>
    </div>
  );
}
