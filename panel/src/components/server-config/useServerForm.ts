import { useEffect, useState } from "react";
import { rebaseForm, rebaseStored, type EditServerForm } from "./config.utils";
import { adoptTags } from "./conflict.utils";

/** useServerForm holds the edited fields; polled values replace only the ones left untouched. */
export function useServerForm(serverName: string, current: EditServerForm) {
  const currentKey = JSON.stringify(current);
  const [{ form, stored }, setState] = useState({ name: serverName, stored: current, form: current });

  useEffect(() => {
    const next = JSON.parse(currentKey) as EditServerForm;
    setState((previous) => {
      if (previous.name !== serverName) return { name: serverName, stored: next, form: next };
      return {
        name: serverName,
        stored: rebaseStored(previous.form, previous.stored, next),
        form: rebaseForm(previous.form, previous.stored, next),
      };
    });
  }, [serverName, currentKey]);

  return {
    form,
    /** The values the edit started from; after a save the saved ones, until the server's own arrive. */
    stored,
    setField<K extends keyof EditServerForm>(key: K, value: EditServerForm[K]) {
      setState((previous) => ({ ...previous, form: { ...previous.form, [key]: value } }));
    },
    discardForm: () => setState({ name: serverName, stored: current, form: current }),
    commitForm: (saved: EditServerForm) => setState((previous) => ({ ...previous, stored: saved })),
    rebaseTags: (tags: string[]) =>
      setState((previous) =>
        previous.name === serverName ? { ...previous, ...adoptTags(previous.form, previous.stored, tags) } : previous,
      ),
  };
}
