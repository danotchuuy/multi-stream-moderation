/** Flags a chatter as a possible spam bot from their very first
 * message, before the sales pitch that follows it.
 *
 * The Kick bots this was built against open with a friendly greeting
 * that is different nearly every time, so it can't be matched as text
 * (that's what the auto-ban list does, and it only catches them at the
 * pitch). What the openers share is their shape, and the accounts
 * sending them share a look. None of these signals is safe alone —
 * plenty of real viewers say hello with an emoji — so each adds to a
 * score, and only an account that clears SUSPECT_THRESHOLD is flagged.
 *
 * This only flags. It is being evaluated: nothing is banned unless a
 * moderator presses Ban. Pure and platform-agnostic, though only the
 * Kick panel uses it. */

export const SUSPECT_THRESHOLD = 4;

/** The bots arrive on a timer: 35 to 36 minutes apart in every sample
 * seen so far. */
const BOT_INTERVAL_MS = 35.5 * 60 * 1000;
const BOT_INTERVAL_TOLERANCE_MS = 2 * 60 * 1000;

const GREETING_PATTERN =
  /^(yo+|hey+|heya|hello|hi+|hiya|howdy|greetings|sup|wsup|wassup|whats? ?up|what's up|good (morning|afternoon|evening))\b/i;
const ENDS_WITH_EMOJI_PATTERN = /\p{Extended_Pictographic}[\u{FE0F}\u{200D}\u{1F3FB}-\u{1F3FF}]*\s*$/u;
const STREAM_WISH_PATTERN = /\b(stream|streams|streaming|broadcast|vibes?|energy|today|day)\b/i;
const VOWELS = /[aeiouy]/gi;

export type SuspectReason =
  | "machine-style name"
  | "odd name"
  | "opens with a greeting"
  | "ends with an emoji"
  | "compliments the stream"
  | "on the bots' schedule";

/** What scoreFirstMessage needs to know about a chatter's opener. */
export type FirstMessage = {
  username: string;
  text: string;
  timestamp: number;
  /** When earlier flagged accounts that were then banned first spoke —
   * what "on the bots' schedule" is measured against. */
  confirmedBotTimes?: number[];
};

function nameScore(username: string): { points: number; reason?: SuspectReason } {
  // Generated names in the samples: words then a run of digits
  // ("ghoststormknight17139"), or a word then a jumble of letters
  // ("StormRvupwn").
  if (/\d{4,}$/.test(username)) return { points: 2, reason: "machine-style name" };
  const letters = username.replace(/[^a-z]/gi, "");
  const tail = letters.slice(-5);
  if (tail.length === 5 && (tail.match(VOWELS)?.length ?? 0) <= 1) {
    return { points: 1, reason: "odd name" };
  }
  return { points: 0 };
}

function onSchedule(timestamp: number, confirmedBotTimes: number[]): boolean {
  return confirmedBotTimes.some((earlier) => {
    const gap = timestamp - earlier;
    if (gap <= 0) return false;
    const intervals = Math.round(gap / BOT_INTERVAL_MS);
    // The tolerance widens with distance, since the interval itself
    // isn't known to better than half a minute.
    return (
      intervals >= 1 &&
      intervals <= 4 &&
      Math.abs(gap - intervals * BOT_INTERVAL_MS) <= BOT_INTERVAL_TOLERANCE_MS * intervals
    );
  });
}

/** Scores a chatter's first message. The caller decides what counts as
 * a first message and who is exempt (see findBotSuspects). */
export function scoreFirstMessage(m: FirstMessage): { score: number; reasons: SuspectReason[] } {
  const reasons: SuspectReason[] = [];
  let score = 0;

  const name = nameScore(m.username);
  score += name.points;
  if (name.reason) reasons.push(name.reason);

  const text = m.text.trim();
  if (GREETING_PATTERN.test(text)) {
    score += 1;
    reasons.push("opens with a greeting");
  }
  if (ENDS_WITH_EMOJI_PATTERN.test(text)) {
    score += 1;
    reasons.push("ends with an emoji");
  }
  if (STREAM_WISH_PATTERN.test(text)) {
    score += 1;
    reasons.push("compliments the stream");
  }
  if (m.confirmedBotTimes && onSchedule(m.timestamp, m.confirmedBotTimes)) {
    score += 1;
    reasons.push("on the bots' schedule");
  }
  return { score, reasons };
}

/** The fields findBotSuspects reads from a chat row. */
export type SuspectSourceMessage<U> = {
  id: string;
  text: string;
  userId: U;
  username: string;
  timestamp: number;
  mod: boolean;
  subscriber: boolean;
  broadcaster: boolean;
  badges: unknown[];
  reply?: unknown;
  deleted?: boolean;
  system?: boolean;
};

export type BotSuspect<U> = {
  userId: U;
  username: string;
  /** The opener that got the account flagged. */
  messageId: string;
  text: string;
  timestamp: number;
  score: number;
  reasons: SuspectReason[];
  /** Set once the account's opener has been deleted — which, on Kick,
   * means it was banned or timed out. */
  banned: boolean;
};

/** findBotSuspects walks a chat log oldest-first and returns every
 * chatter whose first message in it scores at or above
 * SUSPECT_THRESHOLD, keyed by user ID.
 *
 * "First message" means first in the log given, which is all a
 * dashboard has. Anyone with standing in the channel is exempt — a
 * badge of any kind, a moderator, a subscriber, the broadcaster — and
 * so is a reply, which the bots never open with. */
export function findBotSuspects<U, T extends SuspectSourceMessage<U>>(
  messages: T[],
): Map<U, BotSuspect<U>> {
  const seen = new Set<U>();
  const suspects = new Map<U, BotSuspect<U>>();
  const deleted = new Set<string>();
  for (const m of messages) {
    if (m.deleted) deleted.add(m.id);
  }
  // Earlier flagged openers that ended in a ban, for the schedule
  // signal. A flag that was never acted on doesn't count: that would
  // let one false positive make the next more likely.
  const confirmedBotTimes: number[] = [];

  for (const m of messages) {
    if (m.system || seen.has(m.userId)) continue;
    seen.add(m.userId);
    if (m.mod || m.subscriber || m.broadcaster || m.badges.length > 0 || m.reply) continue;

    const { score, reasons } = scoreFirstMessage({
      username: m.username,
      text: m.text,
      timestamp: m.timestamp,
      confirmedBotTimes,
    });
    if (score < SUSPECT_THRESHOLD) continue;

    const banned = deleted.has(m.id);
    if (banned) confirmedBotTimes.push(m.timestamp);
    suspects.set(m.userId, {
      userId: m.userId,
      username: m.username,
      messageId: m.id,
      text: m.text,
      timestamp: m.timestamp,
      score,
      reasons,
      banned,
    });
  }
  return suspects;
}
