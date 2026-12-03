import { useState, type FormEvent } from "react";
import {
  MIN_CONTAINS_LENGTH,
  addAutoBanEntry,
  normalizeBanText,
  removeAutoBanEntry,
  type AutoBanEntry,
  type AutoBanScope,
} from "../lib/autoBan";

type Props = {
  scope: AutoBanScope;
  entries: AutoBanEntry[];
  onError: (message: string) => void;
};

function describeEntry(entry: AutoBanEntry): string {
  const how = entry.match === "contains" ? "Anywhere in a message" : "Whole message";
  return entry.firstMessageOnly ? `${how} · first message only` : how;
}

function EntryRow({ scope, entry, onError }: Pick<Props, "scope" | "onError"> & { entry: AutoBanEntry }) {
  const [busy, setBusy] = useState(false);

  const remove = async () => {
    if (busy) return;
    setBusy(true);
    try {
      await removeAutoBanEntry(scope, entry);
    } catch (err) {
      onError(err instanceof Error ? err.message : "could not remove the entry");
      setBusy(false);
    }
  };

  return (
    <li className="spam-group autoban-entry">
      <div className="autoban-entry-body">
        <div className="spam-group-text">&ldquo;{entry.text}&rdquo;</div>
        <div className="spam-group-meta">{describeEntry(entry)}</div>
      </div>
      <button type="button" className="mod-button" disabled={busy} onClick={remove}>
        Remove
      </button>
    </li>
  );
}

function AddForm({ scope, onError }: Pick<Props, "scope" | "onError">) {
  const [text, setText] = useState("");
  const [contains, setContains] = useState(false);
  const [firstMessageOnly, setFirstMessageOnly] = useState(false);
  const [busy, setBusy] = useState(false);

  // One entry per line, so a batch of stock spam lines can be pasted in
  // at once.
  const lines = text
    .split("\n")
    .map((line) => line.trim())
    .filter((line) => normalizeBanText(line));
  const tooShort =
    contains &&
    lines.some((line) => normalizeBanText(line).replace(/ /g, "").length < MIN_CONTAINS_LENGTH);

  const submit = async (e: FormEvent) => {
    e.preventDefault();
    if (busy || lines.length === 0 || tooShort) return;
    setBusy(true);
    try {
      for (const line of lines) {
        await addAutoBanEntry(scope, {
          text: line,
          match: contains ? "contains" : undefined,
          firstMessageOnly,
        });
      }
      setText("");
    } catch (err) {
      onError(err instanceof Error ? err.message : "could not add the entry");
    } finally {
      setBusy(false);
    }
  };

  return (
    <form className="autoban-form" onSubmit={submit}>
      <textarea
        className="autoban-input"
        rows={2}
        value={text}
        onChange={(e) => setText(e.target.value)}
        placeholder="Message or phrase to auto-ban for — one per line"
        aria-label="Messages or phrases to add, one per line"
        disabled={busy}
      />
      <div className="autoban-form-options">
        <label className="notifications-filter">
          <input
            type="checkbox"
            checked={contains}
            onChange={(e) => setContains(e.target.checked)}
          />
          Match anywhere in a message
        </label>
        <label
          className="notifications-filter"
          title="Only when it is the first thing the chatter says in the chat this dashboard is showing"
        >
          <input
            type="checkbox"
            checked={firstMessageOnly}
            onChange={(e) => setFirstMessageOnly(e.target.checked)}
          />
          Only a chatter's first message
        </label>
        <button
          type="submit"
          className="mod-button mod-button-danger"
          disabled={busy || lines.length === 0 || tooShort}
        >
          {lines.length > 1 ? `Add ${lines.length} entries` : "Add"}
        </button>
      </div>
      {tooShort && (
        <p className="hint">
          A phrase to look for inside messages needs at least {MIN_CONTAINS_LENGTH} characters.
        </p>
      )}
    </form>
  );
}

/** The viewer's auto-ban list for this chat: what's on it, a way to
 * take entries off, and a form to add them by hand (they also arrive
 * from the prompt in AutoBanPrompts). Rendered under the chat panel,
 * collapsed until opened or until the list has something on it. */
export function AutoBanListPanel({ scope, entries, onError }: Props) {
  return (
    <details className="card spam-panel autoban-panel" open={entries.length > 0 || undefined}>
      <summary>
        <h2>Auto-ban list{entries.length > 0 ? ` (${entries.length})` : ""}</h2>
      </summary>
      <p className="hint">
        Anyone who posts something on this list is banned automatically while you have this
        dashboard open, ignoring capitals and spacing. Moderators and the broadcaster are never
        auto-banned, and each ban can be undone.
      </p>
      <AddForm scope={scope} onError={onError} />
      {entries.length > 0 && (
        <ul className="spam-group-list">
          {entries.map((entry) => (
            <EntryRow
              key={`${entry.match ?? "exact"}:${entry.text}`}
              scope={scope}
              entry={entry}
              onError={onError}
            />
          ))}
        </ul>
      )}
    </details>
  );
}
