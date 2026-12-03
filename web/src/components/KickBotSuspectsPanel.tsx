import { useState } from "react";
import type { BotSuspect } from "../lib/botSuspicion";
import { formatClockTime } from "../lib/formatTime";

type Props = {
  /** Flagged chatters who haven't been banned or dismissed. */
  suspects: BotSuspect<number>[];
  onBan: (suspect: BotSuspect<number>) => Promise<void>;
  onDismiss: (suspect: BotSuspect<number>) => void;
};

function SuspectRow({ suspect, onBan, onDismiss }: Omit<Props, "suspects"> & { suspect: BotSuspect<number> }) {
  const [busy, setBusy] = useState(false);

  const ban = async () => {
    if (busy) return;
    setBusy(true);
    try {
      await onBan(suspect);
    } finally {
      setBusy(false);
    }
  };

  return (
    <li className="spam-group">
      <div className="spam-group-text">
        {suspect.username}{" "}
        <span className="chat-timestamp">{formatClockTime(suspect.timestamp)}</span>
      </div>
      <div>&ldquo;{suspect.text}&rdquo;</div>
      <div className="spam-group-meta">{suspect.reasons.join(" · ")}</div>
      <div className="mod-controls">
        <button type="button" className="mod-button mod-button-danger" disabled={busy} onClick={ban}>
          Ban
        </button>
        <button
          type="button"
          className="mod-button"
          disabled={busy}
          onClick={() => onDismiss(suspect)}
          title="Clear the flag and record it as a false alarm"
        >
          Not a bot
        </button>
      </div>
    </li>
  );
}

/** Lists chatters flagged as possible spam bots from their first
 * message (see useKickBotSuspects), each with a one-click Ban and a
 * "Not a bot" to clear a false alarm. Rendered under the Kick chat
 * panel, newest first; hidden while nobody is flagged. The same Ban
 * button also sits on the flagged chatter's messages in the chat log. */
export function KickBotSuspectsPanel({ suspects, onBan, onDismiss }: Props) {
  if (suspects.length === 0) {
    return null;
  }

  return (
    <div className="card spam-panel">
      <h2>Possible bots</h2>
      <p className="hint">
        Flagged from their first message: a new chatter with a generated-looking name opening
        with a greeting, like the spam bots do. This is a trial and nothing is banned unless
        you press Ban, so it will sometimes flag a real viewer saying hello.
      </p>
      <ul className="spam-group-list">
        {[...suspects].reverse().map((suspect) => (
          <SuspectRow key={suspect.messageId} suspect={suspect} onBan={onBan} onDismiss={onDismiss} />
        ))}
      </ul>
    </div>
  );
}
