import { useId, useState, type KeyboardEvent } from "react";
import * as Popover from "@radix-ui/react-popover";
import { Check, ChevronDown } from "lucide-react";
import { useTranslation } from "react-i18next";
import { Input } from "@/components/ui/input";
import { selectTriggerClass } from "@/components/ui/select";
import { cn } from "@/lib/utils";

export interface ServerChoice {
  name: string;
  displayName?: string;
}

/** From this many servers on, the list has a search field. */
const SEARCH_FROM = 8;

function matches(server: ServerChoice, filter: string): boolean {
  const term = filter.trim().toLowerCase();
  return server.name.toLowerCase().includes(term) || !!server.displayName?.toLowerCase().includes(term);
}

interface ServerSelectProps {
  id: string;
  servers: ServerChoice[];
  /** Empty when no server is chosen. */
  value: string;
  onChange: (name: string) => void;
  disabled?: boolean;
  /** Names the choice of no server; without it, one has to be chosen. */
  none?: string;
}

export function ServerSelect({ id, servers, value, onChange, disabled, none }: ServerSelectProps) {
  const { t } = useTranslation("admin");
  const listId = useId();
  const [open, setOpen] = useState(false);
  const [filter, setFilter] = useState("");
  const [active, setActive] = useState(0);

  const chosen = servers.find((s) => s.name === value) ?? (value ? { name: value } : null);
  const found = servers.filter((s) => matches(s, filter));
  const options: ServerChoice[] = none && !filter.trim() ? [{ name: "", displayName: none }, ...found] : found;

  function changeOpen(next: boolean) {
    setOpen(next);
    setFilter("");
    const all = none ? ["", ...servers.map((s) => s.name)] : servers.map((s) => s.name);
    setActive(Math.max(0, all.indexOf(value)));
  }

  function pick(name: string) {
    onChange(name);
    setOpen(false);
  }

  function onKeyDown(e: KeyboardEvent) {
    if (e.nativeEvent.isComposing || options.length === 0) return;
    if (e.key === "ArrowDown") setActive((active + 1) % options.length);
    else if (e.key === "ArrowUp") setActive((active - 1 + options.length) % options.length);
    else if (e.key === "Enter") pick(options[active].name);
    else return;
    e.preventDefault();
  }

  const listbox = { "aria-controls": listId, "aria-activedescendant": options[active] ? `${listId}-${active}` : undefined };
  return (
    <Popover.Root open={open} onOpenChange={changeOpen} modal>
      <Popover.Trigger id={id} role="combobox" aria-haspopup="listbox" disabled={disabled} className={selectTriggerClass}>
        <span>{chosen ? <ServerName server={chosen} /> : none ?? t("entry_select_server")}</span>
        <ChevronDown className="h-3.5 w-3.5 shrink-0 text-muted-foreground transition-transform duration-150 ease-out group-data-[state=open]:rotate-180" />
      </Popover.Trigger>
      <Popover.Portal>
        <Popover.Content
          align="start"
          sideOffset={4}
          onKeyDown={onKeyDown}
          className={cn(
            "z-50 w-(--radix-popover-trigger-width) rounded-lg border border-border bg-popover text-popover-foreground shadow-lg outline-hidden",
            "data-[state=open]:animate-in data-[state=open]:fade-in-0 data-[state=closed]:animate-out data-[state=closed]:fade-out-0",
          )}
        >
          {servers.length >= SEARCH_FROM && (
            <div className="border-b border-border p-1.5">
              <Input
                value={filter}
                autoComplete="off"
                role="combobox"
                aria-expanded
                aria-label={t("assign_find_server")}
                placeholder={t("assign_find_server")}
                {...listbox}
                onChange={(e) => {
                  setFilter(e.target.value);
                  setActive(0);
                }}
              />
            </div>
          )}
          {options.length === 0 && <p className="px-3 py-4 text-center text-xs text-muted-foreground">{t("servers:search_no_match")}</p>}
          <ul id={listId} role="listbox" tabIndex={0} {...listbox} className="max-h-60 overflow-y-auto p-1 outline-hidden empty:hidden">
            {options.map((server, i) => (
              <li
                key={server.name}
                id={`${listId}-${i}`}
                role="option"
                aria-selected={server.name === value}
                ref={i === active ? (row) => row?.scrollIntoView({ block: "nearest" }) : undefined}
                onPointerMove={() => setActive(i)}
                onClick={() => pick(server.name)}
                className={cn("relative cursor-default select-none rounded-md py-1.5 pl-7 pr-2 text-[13px]", i === active && "bg-accent text-accent-foreground")}
              >
                {server.name === value && <Check className="absolute left-2 top-2 h-3.5 w-3.5" />}
                <ServerName server={server} />
              </li>
            ))}
          </ul>
        </Popover.Content>
      </Popover.Portal>
    </Popover.Root>
  );
}

function ServerName({ server }: { server: ServerChoice }) {
  const { name, displayName } = server;
  if (!name || !displayName || displayName === name) return <span className="block truncate">{displayName || name}</span>;
  return (
    <span className="flex min-w-0 items-baseline justify-between gap-3">
      <span className="truncate">{displayName}</span>
      <span className="truncate text-xs text-muted-foreground">{name}</span>
    </span>
  );
}
