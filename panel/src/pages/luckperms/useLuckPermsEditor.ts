import { useState, type SubmitEvent } from "react";
import { useTranslation } from "react-i18next";
import { api, errorCode, humanizeError } from "@/lib/api";
import { MC_NAME } from "@/lib/naming";
import type { AccessResult } from "@/lib/types";
import { LP_GROUP, LP_NODE, LP_WORLD, type ActionHistoryItem } from "./luckperms.utils";

interface FormFeedback {
  kind: "ok" | "warn" | "err";
  msg: string;
  /** The group that could not be added because LuckPerms does not have it. */
  missingGroup?: string;
}

export function useLuckPermsEditor({
  name,
  selectedPlayer,
  onSelectedPlayerChange,
  reloadLp,
}: {
  name: string;
  selectedPlayer: string;
  onSelectedPlayerChange: (player: string) => void;
  reloadLp: () => void;
}) {
  const { t } = useTranslation("servers");
  const [searchQuery, setSearchQuery] = useState("");
  const [groupNameInput, setGroupNameInput] = useState("");
  const [permNodeInput, setPermNodeInput] = useState("");
  const [permValueInput, setPermValueInput] = useState(true);
  const [permWorldInput, setPermWorldInput] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [formFeedback, setFormFeedback] = useState<FormFeedback | null>(null);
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

  function openPlayer(player: string) {
    if (player === selectedPlayer) reloadLp();
    onSelectedPlayerChange(player);
    setFormFeedback(null);
  }

  function selectPlayer(player: string) {
    openPlayer(player);
    setSearchQuery(player);
  }

  function handleSearch(e: SubmitEvent) {
    e.preventDefault();
    const query = searchQuery.trim();
    if (query && MC_NAME.test(query)) {
      openPlayer(query);
    } else {
      setFormFeedback({ kind: "err", msg: t("luckperms_error_invalid_player") });
    }
  }

  // Returns false when nothing changed, so the typed form keeps its input.
  async function mutate(
    run: () => Promise<AccessResult>,
    item: Pick<ActionHistoryItem, "type" | "action" | "target" | "value" | "world">,
    successMsg?: string,
  ): Promise<boolean> {
    if (!selectedPlayer || submitting) return false;
    setSubmitting(true);
    setFormFeedback(null);
    try {
      const res = await run();
      reloadLp();
      if (res.result === "unchanged") {
        setFormFeedback({ kind: "warn", msg: `${t("luckperms_unchanged")}\n${res.output}`.trim() });
        return false;
      }
      const confirmed = res.result === "changed";
      if (!confirmed) {
        setFormFeedback({ kind: "warn", msg: t("luckperms_unconfirmed") });
      } else if (successMsg) {
        setFormFeedback({ kind: "ok", msg: successMsg });
      }
      addHistoryItem({
        ...item,
        player: selectedPlayer,
        confirmed,
        undo: res.undo,
        output: res.output || t("luckperms_no_output"),
      });
      return true;
    } catch (err) {
      reloadLp();
      const missing = item.action === "add" && errorCode(err) === "luckperms_group_unknown";
      setFormFeedback({ kind: "err", msg: humanizeError(err), missingGroup: missing ? item.target : undefined });
      return false;
    } finally {
      setSubmitting(false);
    }
  }

  async function changeGroup(action: "add" | "remove", groupName: string): Promise<boolean> {
    if (!LP_GROUP.test(groupName)) {
      setFormFeedback({ kind: "err", msg: t("luckperms_error_invalid_group") });
      return false;
    }
    return mutate(() => api.accessGroup(name, action, selectedPlayer, groupName), {
      type: "group",
      action,
      target: groupName,
    });
  }

  async function handleCreateGroup(groupName: string) {
    const done = await mutate(
      async () => {
        await api.createLuckPermsGroup(name, groupName);
        return api.accessGroup(name, "add", selectedPlayer, groupName);
      },
      { type: "group", action: "add", target: groupName },
      t("luckperms_group_created", { group: groupName }),
    );
    if (done) setGroupNameInput("");
  }

  // Validates the node and optional world from the permission form before mutating.
  function typedPermission(): { node: string; world: string } | null {
    const node = permNodeInput.trim();
    const world = permWorldInput.trim();
    if (!LP_NODE.test(node)) {
      setFormFeedback({ kind: "err", msg: t("luckperms_error_invalid_node") });
      return null;
    }
    if (world !== "" && !LP_WORLD.test(world)) {
      setFormFeedback({ kind: "err", msg: t("luckperms_error_invalid_world") });
      return null;
    }
    return { node, world };
  }

  function clearPermissionForm() {
    setPermNodeInput("");
    setPermWorldInput("");
  }

  async function handleAddPermission(e: SubmitEvent) {
    e.preventDefault();
    if (!selectedPlayer || !permNodeInput.trim() || submitting) return;
    const typed = typedPermission();
    if (!typed) return;
    const { node } = typed;
    const world = typed.world || undefined;
    const done = await mutate(() => api.accessPermission(name, "set", selectedPlayer, node, permValueInput, world), {
      type: "permission",
      action: "set",
      target: node,
      value: permValueInput,
      world,
    });
    if (done) clearPermissionForm();
  }

  function handleRemovePermission(node: string, world?: string) {
    return mutate(() => api.accessPermission(name, "unset", selectedPlayer, node, undefined, world), {
      type: "permission",
      action: "unset",
      target: node,
      world,
    });
  }

  async function handleRemoveTypedPermission() {
    if (!selectedPlayer || !permNodeInput.trim() || submitting) return;
    const typed = typedPermission();
    if (!typed) return;
    if (await handleRemovePermission(typed.node, typed.world || undefined)) clearPermissionForm();
  }

  async function handleRevert(item: ActionHistoryItem) {
    const undo = item.undo;
    if (submitting || item.reverted || !undo) return;
    setSubmitting(true);
    setFormFeedback(null);

    try {
      const res =
        undo.action === "add" || undo.action === "remove"
          ? await api.accessGroup(name, undo.action, item.player, item.target)
          : await api.accessPermission(name, undo.action, item.player, item.target, undo.value, item.world);
      if (res.result === "unknown") {
        setFormFeedback({ kind: "warn", msg: t("luckperms_unconfirmed") });
      } else {
        setHistory((prev) => prev.map((h) => (h.id === item.id ? { ...h, reverted: true } : h)));
        setFormFeedback({ kind: "ok", msg: t("luckperms_revert_success") });
      }
      if (selectedPlayer === item.player) {
        reloadLp();
      }
    } catch (err) {
      if (selectedPlayer === item.player) reloadLp();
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
    handleAddGroup: (groupName: string) => changeGroup("add", groupName),
    handleRemoveGroup: (groupName: string) => changeGroup("remove", groupName),
    handleCreateGroup,
    handleAddPermission,
    handleRemovePermission,
    handleRemoveTypedPermission,
    handleRevert,
  };
}
