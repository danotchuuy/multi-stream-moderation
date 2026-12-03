import { useState } from "react";
import { removeAutoBanEntry, type AutoBanEntry, type AutoBanScope } from "../lib/autoBan";

type Props = {
  scope: AutoBanScope;
  entries: AutoBanEntry[];
  onError: (message: string) => void;
};

function EntryRow({ scope, entry, onError }: Pick<Props, "scope" | "onError"> & { entry: AutoBanEntry }) {
  const [busy, setBusy] = useState(false);

  const remove = async () => {
    if (busy) return;
    setBusy(true);
    try {
      await removeAutoBanEntry(scope, entry.text);
    } catch (err) {
      onError(err instanceof Error ? err.message : "could not remove the entry");
      setBusy(false);
    }
  };

  return (
    <li className="spam-group autoban-entry">
      <div className="spam-group-text">&ldquo;{entry.text}&rdquo;</div>
      <button type="button" className="mod-button" disabled={busy} onClick={remove}>
        Remove
      </button>
    </li>
  );
}

/** Lists the messages on the viewer's auto-ban list for this chat, so
 * an entry can be taken back off. Rendered under the chat panel;
 * hidden entirely while the list is empty. Entries are added from the
 * prompt in AutoBanPrompts. */
export function AutoBanListPanel({ scope, entries, onError }: Props) {
  if (entries.length === 0) {
    return null;
  }

  return (
    <div className="card spam-panel">
      <h2>Auto-ban list</h2>
      <p className="hint">
        Anyone who posts one of these messages is banned automatically while you have this
        dashboard open. Moderators and the broadcaster are never auto-banned, and each ban
        can be undone.
      </p>
      <ul className="spam-group-list">
        {entries.map((entry) => (
          <EntryRow key={entry.text} scope={scope} entry={entry} onError={onError} />
        ))}
      </ul>
    </div>
  );
}
