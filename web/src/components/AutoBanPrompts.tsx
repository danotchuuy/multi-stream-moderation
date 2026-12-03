import { useState } from "react";
import {
  acceptAutoBanSuggestion,
  closeAutoBanSuggestion,
  declineAutoBanSuggestion,
  useAutoBanSuggestions,
  type AutoBanSuggestion,
} from "../lib/autoBan";
import { PLATFORM_LABEL } from "./UndoToasts";

const MAX_PREVIEW_LENGTH = 140;

function preview(text: string): string {
  return text.length > MAX_PREVIEW_LENGTH ? `${text.slice(0, MAX_PREVIEW_LENGTH)}…` : text;
}

function AutoBanPrompt({ suggestion }: { suggestion: AutoBanSuggestion }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const run = async (action: (s: AutoBanSuggestion) => Promise<void>) => {
    if (busy) return;
    setBusy(true);
    setError(null);
    try {
      await action(suggestion);
    } catch (err) {
      setError(err instanceof Error ? err.message : "request failed");
      setBusy(false);
    }
  };

  return (
    <li className="autoban-prompt" role="status">
      <div className="autoban-prompt-body">
        <span className={`platform-badge ${suggestion.platform}-badge`}>
          {PLATFORM_LABEL[suggestion.platform]}
        </span>{" "}
        You've banned {suggestion.count} chatters for posting{" "}
        <q className="autoban-prompt-text">{preview(suggestion.text)}</q>. Ban anyone else who
        posts it automatically?
        {error && <span className="error"> — {error}</span>}
      </div>
      <div className="autoban-prompt-actions">
        <button
          type="button"
          className="undo-toast-button"
          disabled={busy}
          onClick={() => run(acceptAutoBanSuggestion)}
        >
          Add to auto-ban list
        </button>
        <button
          type="button"
          className="undo-toast-button"
          disabled={busy}
          onClick={() => run(declineAutoBanSuggestion)}
          title="Never offer to auto-ban this message again"
        >
          Don't ask again
        </button>
        <button
          type="button"
          className="undo-toast-dismiss"
          aria-label="Not now"
          title="Not now"
          onClick={() => closeAutoBanSuggestion(suggestion)}
        >
          ×
        </button>
      </div>
    </li>
  );
}

/** AutoBanPrompts asks, once the viewer has banned more than one
 * chatter over the same message, whether to add that message to the
 * channel's auto-ban list (see useAutoBan). Stacked at the bottom-left
 * of the window, opposite the Undo toasts, and — unlike those — left up
 * until answered. */
export function AutoBanPrompts() {
  const suggestions = useAutoBanSuggestions();
  if (suggestions.length === 0) return null;

  return (
    <ul className="autoban-prompts" aria-live="polite">
      {suggestions.map((s) => (
        <AutoBanPrompt key={s.id} suggestion={s} />
      ))}
    </ul>
  );
}
