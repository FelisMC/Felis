import { useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { api, humanizeError } from "@/lib/api";
import { LP_CTX, LP_NODE, MC_NAME, type ActionHistoryItem } from "./luckperms.utils";

interface LuckPermsProfile {
  groups?: string[];
  permissions?: Array<{ node: string; value: boolean; world?: string }>;
  output?: string;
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

  function handleSearch(e: FormEvent) {
    e.preventDefault();
    const query = searchQuery.trim();
    if (query && MC_NAME.test(query)) {
      onSelectedPlayerChange(query);
      setFormFeedback(null);
    } else {
      setFormFeedback({ kind: "err", msg: t("luckperms_error_invalid_player") });
    }
  }

  async function handleAddGroup(groupName: string) {
    if (!selectedPlayer || submitting) return;
    setSubmitting(true);
    setFormFeedback(null);
    try {
      const res = await api.accessGroup(name, "add", selectedPlayer, groupName);
      addHistoryItem({
        type: "group",
        player: selectedPlayer,
        action: "add",
        target: groupName,
        status: "success",
        output: res.output || t("luckperms_no_output"),
      });
      reloadLp();
    } catch (err) {
      setFormFeedback({ kind: "err", msg: humanizeError(err) });
    } finally {
      setSubmitting(false);
    }
  }

  // Returns whether the server took the removal, so the typed form can clear itself.
  async function handleRemoveGroup(groupName: string): Promise<boolean> {
    if (!selectedPlayer || submitting) return false;
    setSubmitting(true);
    setFormFeedback(null);
    try {
      const res = await api.accessGroup(name, "remove", selectedPlayer, groupName);
      addHistoryItem({
        type: "group",
        player: selectedPlayer,
        action: "remove",
        target: groupName,
        status: "success",
        output: res.output || t("luckperms_no_output"),
      });
      reloadLp();
      return true;
    } catch (err) {
      setFormFeedback({ kind: "err", msg: humanizeError(err) });
      return false;
    } finally {
      setSubmitting(false);
    }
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

  // Revert only from a successful prior read, matching node and world case-insensitively.
  function priorValue(node: string, world: string): boolean | undefined {
    if (lpUnread || lpLoading) return undefined;
    return lpInfo?.permissions?.find(
      (p) => p.node.toLowerCase() === node.toLowerCase() && (p.world ?? "").toLowerCase() === world.toLowerCase(),
    )?.value;
  }

  async function handleAddPermission(e: FormEvent) {
    e.preventDefault();
    if (!selectedPlayer || !permNodeInput.trim() || submitting) return;
    const typed = typedPermission();
    if (!typed) return;
    const { node, world } = typed;
    const prior = priorValue(node, world);

    setSubmitting(true);
    setFormFeedback(null);
    try {
      const res = await api.accessPermission(name, "set", selectedPlayer, node, permValueInput, world || undefined);
      addHistoryItem({
        type: "permission",
        player: selectedPlayer,
        action: "set",
        target: node,
        value: permValueInput,
        world: world || undefined,
        undo: prior === undefined ? { action: "unset" } : { action: "set", value: prior },
        status: "success",
        output: res.output || t("luckperms_no_output"),
      });
      setPermNodeInput("");
      setPermWorldInput("");
      reloadLp();
    } catch (err) {
      setFormFeedback({ kind: "err", msg: humanizeError(err) });
    } finally {
      setSubmitting(false);
    }
  }

  // Returns whether the server took the unset; only known prior values can be reverted.
  async function handleRemovePermission(node: string, world?: string, value?: boolean): Promise<boolean> {
    if (!selectedPlayer || submitting) return false;
    setSubmitting(true);
    setFormFeedback(null);
    try {
      const res = await api.accessPermission(name, "unset", selectedPlayer, node, undefined, world || undefined);
      addHistoryItem({
        type: "permission",
        player: selectedPlayer,
        action: "unset",
        target: node,
        value,
        world: world || undefined,
        undo: value === undefined ? undefined : { action: "set", value },
        status: "success",
        output: res.output || t("luckperms_no_output"),
      });
      reloadLp();
      return true;
    } catch (err) {
      setFormFeedback({ kind: "err", msg: humanizeError(err) });
      return false;
    } finally {
      setSubmitting(false);
    }
  }

  async function handleRemoveTypedPermission() {
    if (!selectedPlayer || !permNodeInput.trim() || submitting) return;
    const typed = typedPermission();
    if (!typed) return;
    if (await handleRemovePermission(typed.node, typed.world, priorValue(typed.node, typed.world))) {
      setPermNodeInput("");
      setPermWorldInput("");
    }
  }

  async function handleRevert(item: ActionHistoryItem) {
    if (submitting || item.reverted) return;
    setSubmitting(true);
    setFormFeedback(null);

    try {
      if (item.type === "group") {
        const inverseAction = item.action === "add" ? "remove" : "add";
        await api.accessGroup(name, inverseAction, item.player, item.target);
      } else {
        const undo = item.undo;
        if (!undo) return;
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
