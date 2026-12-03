import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { findBotSuspects, type BotSuspect } from "./botSuspicion";
import { reportKickBotFlag } from "./kickApi";
import type { KickDisplayMessage } from "./useKickChatStream";

/** A flag is only reported to the server's record if the opener is this
 * fresh when the dashboard sees it, so history replayed on connect (or
 * after a deploy) isn't reported a second time. */
const MAX_REPORT_AGE_MS = 2 * 60 * 1000;

/** useKickBotSuspects flags Kick chatters whose first message looks
 * like a spam bot's opener (see botSuspicion.ts).
 *
 * This is a trial: it only flags. Each fresh flag, and each "not a bot"
 * a moderator gives, is sent to the server's chat record so the flag's
 * accuracy can be measured before it's trusted to ban anyone.
 *
 * Returns every flagged chatter still in the chat log, minus the ones
 * dismissed this session, and the function that dismisses one. */
export function useKickBotSuspects(
  channel: string,
  messages: KickDisplayMessage[],
  enabled: boolean,
) {
  const [dismissed, setDismissed] = useState<Set<number>>(() => new Set());
  const reported = useRef(new Set<string>());

  useEffect(() => {
    setDismissed(new Set());
    reported.current = new Set();
  }, [channel]);

  const all = useMemo(
    () => (enabled ? findBotSuspects<number, KickDisplayMessage>(messages) : null),
    [messages, enabled],
  );

  useEffect(() => {
    if (!all) return;
    const now = Date.now();
    for (const suspect of all.values()) {
      if (reported.current.has(suspect.messageId)) continue;
      reported.current.add(suspect.messageId);
      if (now - suspect.timestamp > MAX_REPORT_AGE_MS) continue;
      reportKickBotFlag(channel, "flag", suspect).catch((err) =>
        console.warn("could not record the bot flag", err),
      );
    }
  }, [all, channel]);

  const suspects = useMemo(() => {
    const out = new Map<number, BotSuspect<number>>();
    if (!all) return out;
    for (const [userId, suspect] of all) {
      if (!dismissed.has(userId)) out.set(userId, suspect);
    }
    return out;
  }, [all, dismissed]);

  const dismiss = useCallback(
    (suspect: BotSuspect<number>) => {
      setDismissed((prev) => new Set(prev).add(suspect.userId));
      reportKickBotFlag(channel, "notbot", suspect).catch((err) =>
        console.warn("could not record the dismissal", err),
      );
    },
    [channel],
  );

  return { suspects, dismiss };
}
