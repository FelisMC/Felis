import type { InputHTMLAttributes } from "react";
import { Search } from "lucide-react";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";

type Props = Omit<InputHTMLAttributes<HTMLInputElement>, "value" | "onChange"> & {
  value: string;
  onChange: (value: string) => void;
};

export function SearchInput({ value, onChange, className, ...props }: Props) {
  return (
    <div className={cn("relative min-w-[13rem] flex-1", className)}>
      <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
      <Input {...props} value={value} onChange={(e) => onChange(e.target.value)} className="pl-8" />
    </div>
  );
}
