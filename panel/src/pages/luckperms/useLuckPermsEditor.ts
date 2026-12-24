import { useState, type SubmitEvent } from "react";
import { useTranslation } from "react-i18next";
import { api, humanizeError } from "@/lib/api";
import { MC_NAME } from "@/lib/naming";
import { LP_CTX, LP_NODE, type ActionHistoryItem } from "./luckperms.utils";

interface LuckPermsProfile {
  groups?: string[];
  permissions?: Array<{ node: string; value: boolean; world?: string }>;
  output?: string;
}

function undoTo(value: boolean | undefined): ActionHistoryItem["undo"] {
  return value === undefined ? { action: "unset" } : { action: "set", value };
}

export function useLuckPermsEditor({
  name,
  selectedPlayer,
  onSelectedPlayerChange,
  lpInfo,
  lpUnread,
  lpLoading,
  reloadLp,
}: {
  name: string;
  selectedPlayer: string;
  onSelectedPlayerChange: (player: string) => void;
  lpInfo: LuckPermsProfile | null;
  lpUnread: boolean;
  lpLoading: boolean;
  reloadLp: () => void;
}) {
  const { t } = useTranslation("servers");
  const [searchQuery, setSearchQuery] = useState("");
  const [groupNameInput, setGroupNameInput] = useState("");
  const [permNodeInput, setPermNodeInput] = useState("");
  const [permValueInput, setPermValueInput] = useState(true);
  const [permWorldInput, setPermWorldInput] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [formFeedback, setFormFeedback] = useState<{ kind: "ok" | "err"; msg: string } | null>(null);
  const [history, setHistory] = useState<ActionHistoryItem[]>([]);

  function addHistoryItem(item: Omit<ActionHistoryItem, "id" | "timestamp">) {
    const newItem: ActionHistoryItem = {
      ...item,
      id: Math.random().toString(36).substring(2, 9),
      timestamp: new Date().toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" }),
    };
    setHistory((prev) => [newItem, ...prev].slice(0, 30));
  }

  function clearHistory() {
    setHistory([]);
  }

  function selectPlayer(player: string) {
    onSelectedPlayerChange(player);
    setSearchQuery(player);
    setFormFeedback(null);
  }

  function handleSearch(e: SubmitEvent) {
    e.preventDefault();
    const query = searchQuery.trim();
    if (query && MC_NAME.test(query)) {
      onSelectedPlayerChange(query);
      setFormFeedback(null);
    } else {
      setFormFeedback({ kind: "err", msg: t("luckperms_error_invalid_player") });
    }
  }

  // Returns whether the server took the change, so the typed form can clear itself.
  async function mutate(
    run: () => Promise<{ output?: string }>,
    item: Omit<ActionHistoryItem, "id" | "timestamp" | "player" | "output">,
  ): Promise<boolean> {
    if (!selectedPlayer || submitting) return false;
    setSubmitting(true);
    setFormFeedback(null);
    try {
      const res = await run();
      addHistoryItem({ ...item, player: selectedPlayer, output: res.output || t("luckperms_no_output") });
      reloadLp();
      return true;
    } catch (err) {
      setFormFeedback({ kind: "err", msg: humanizeError(err) });
      return false;
    } finally {
      setSubmitting(false);
    }
  }

  // Membership from a successful read; undefined while it is unknown.
  function knownMember(groupName: string): boolean | undefined {
    if (lpUnread || lpLoading || !lpInfo) return undefined;
    return (lpInfo.groups ?? []).some((g) => g.toLowerCase() === groupName.toLowerCase());
  }

  function handleAddGroup(groupName: string) {
    return mutate(() => api.accessGroup(name, "add", selectedPlayer, groupName), {
      type: "group",
      action: "add",
      target: groupName,
      undo: knownMember(groupName) === false ? { action: "remove" } : undefined,
    });
  }

  function handleRemoveGroup(groupName: string) {
    return mutate(() => api.accessGroup(name, "remove", selectedPlayer, groupName), {
      type: "group",
      action: "remove",
      target: groupName,
      undo: knownMember(groupName) === true ? { action: "add" } : undefined,
    });
  }

  // Validates the node and optional world from the permission form before mutating.
  function typedPermission(): { node: string; world: string } | null {
    const node = permNodeInput.trim();
    const world = permWorldInput.trim();
    if (!LP_NODE.test(node)) {
      setFormFeedback({ kind: "err", msg: t("luckperms_error_invalid_node") });
      return null;
    }
    if (world !== "" && !LP_CTX.test(world)) {
      setFormFeedback({ kind: "err", msg: t("luckperms_error_invalid_world") });
      return null;
    }
    return { node, world };
  }

  // The node's value from a successful read, matching node and world case-insensitively; null while it is unknown.
  function priorValue(node: string, world: string): { value?: boolean } | null {
    if (lpUnread || lpLoading || !lpInfo) return null;
    return {
      value: lpInfo.permissions?.find(
        (p) => p.node.toLowerCase() === node.toLowerCase() && (p.world ?? "").toLowerCase() === world.toLowerCase(),
      )?.value,
    };
  }

  async function handleAddPermission(e: SubmitEvent) {
    e.preventDefault();
    if (!selectedPlayer || !permNodeInput.trim() || submitting) return;
    const typed = typedPermission();
    if (!typed) return;
    const { node, world } = typed;
    const prior = priorValue(node, world);
    const done = await mutate(
      () => api.accessPermission(name, "set", selectedPlayer, node, permValueInput, world || undefined),
      {
        type: "permission",
        action: "set",
        target: node,
        value: permValueInput,
        world: world || undefined,
        undo: prior ? undoTo(prior.value) : undefined,
      },
    );
    if (done) {
      setPermNodeInput("");
      setPermWorldInput("");
    }
  }

  // Only known prior values can be reverted.
  function handleRemovePermission(node: string, world?: string, value?: boolean) {
    return mutate(() => api.accessPermission(name, "unset", selectedPlayer, node, undefined, world || undefined), {
      type: "permission",
      action: "unset",
      target: node,
      value,
      world: world || undefined,
      undo: value === undefined ? undefined : { action: "set", value },
    });
  }

  async function handleRemoveTypedPermission() {
    if (!selectedPlayer || !permNodeInput.trim() || submitting) return;
    const typed = typedPermission();
    if (!typed) return;
    if (await handleRemovePermission(typed.node, typed.world, priorValue(typed.node, typed.world)?.value)) {
      setPermNodeInput("");
      setPermWorldInput("");
    }
  }

  async function handleRevert(item: ActionHistoryItem) {
    const undo = item.undo;
    if (submitting || item.reverted || !undo) return;
    setSubmitting(true);
    setFormFeedback(null);

    try {
      if (undo.action === "add" || undo.action === "remove") {
        await api.accessGroup(name, undo.action, item.player, item.target);
      } else {
        await api.accessPermission(
          name,
          undo.action,
          item.player,
          item.target,
          undo.action === "set" ? undo.value : undefined,
          item.world || undefined,
        );
      }

      setHistory((prev) => prev.map((h) => (h.id === item.id ? { ...h, reverted: true } : h)));
      setFormFeedback({ kind: "ok", msg: t("luckperms_revert_success") });
      if (selectedPlayer === item.player) {
        reloadLp();
      }
    } catch (err) {
      setFormFeedback({ kind: "err", msg: t("luckperms_revert_failed", { reason: humanizeError(err) }) });
    } finally {
      setSubmitting(false);
    }
  }

  return {
    searchQuery,
    setSearchQuery,
    groupNameInput,
    setGroupNameInput,
    permNodeInput,
    setPermNodeInput,
    permValueInput,
    setPermValueInput,
    permWorldInput,
    setPermWorldInput,
    submitting,
    formFeedback,
    history,
    clearHistory,
    selectPlayer,
    handleSearch,
    handleAddGroup,
    handleRemoveGroup,
    handleAddPermission,
    handleRemovePermission,
    handleRemoveTypedPermission,
    handleRevert,
  };
}
