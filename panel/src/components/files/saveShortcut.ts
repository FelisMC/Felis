import type { KeyboardEvent } from "react";

export function onSaveShortcut(save: () => void) {
  return (event: KeyboardEvent) => {
    if (event.defaultPrevented || !(event.ctrlKey || event.metaKey) || event.key.toLowerCase() !== "s") return;
    event.preventDefault();
    save();
  };
}
