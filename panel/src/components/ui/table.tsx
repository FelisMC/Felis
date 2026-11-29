import * as React from "react";
import { cn } from "@/lib/utils";

export function Table({
  className,
  responsive = "scroll",
  ...props
}: React.TableHTMLAttributes<HTMLTableElement> & { responsive?: "scroll" | "stack" }) {
  const table = <table className={cn("w-full border-collapse text-sm", className)} {...props} />;
  if (responsive === "stack") return table;
  return <div className="w-full overflow-x-auto">{table}</div>;
}

export function TableHeader({ className, ...props }: React.HTMLAttributes<HTMLTableSectionElement>) {
  return <thead className={cn("border-b border-border/60 bg-muted text-left text-[11px] text-muted-foreground", className)} {...props} />;
}

export function TableBody({ className, ...props }: React.HTMLAttributes<HTMLTableSectionElement>) {
  return <tbody className={cn("divide-y divide-border/60", className)} {...props} />;
}

export function TableRow({ className, ...props }: React.HTMLAttributes<HTMLTableRowElement>) {
  return <tr className={cn("transition-colors hover:bg-accent/40", className)} {...props} />;
}

export function TableHead({ className, ...props }: React.ThHTMLAttributes<HTMLTableCellElement>) {
  return <th className={cn("px-3.5 py-2 font-normal", className)} {...props} />;
}

export function TableCell({ className, ...props }: React.TdHTMLAttributes<HTMLTableCellElement>) {
  return <td className={cn("px-3.5 py-2.5", className)} {...props} />;
}

export function TableEmptyRow({ colSpan, children }: { colSpan: number; children: React.ReactNode }) {
  return (
    <tr>
      <td colSpan={colSpan} className="px-4 py-8 text-center text-xs text-muted-foreground">
        {children}
      </td>
    </tr>
  );
}
