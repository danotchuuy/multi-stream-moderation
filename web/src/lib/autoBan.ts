import { useEffect, useMemo, useRef, useSyncExternalStore } from "react";
import { recordBan, type ModPlatform } from "./moderationActionsStore";

/** Which auto-ban list something belongs to. `channel` is the channel
 * name on Twitch and Kick, and the broadcaster's channel ID on YouTube
 * (whose live chat IDs change with every stream). The server further
 * keys each list by the signed-in account — see autoBanStore in
 * internal/server/autoban.go for why a list is per moderator. */
export type AutoBanScope = {
  platform: ModPlatform;
  channel: string;
};

/** One entry on an auto-ban list (see autoBanEntry in
 * internal/server/autoban.go). */
export type AutoBanEntry = {
  text: string;
  addedAt: number;
  /** "contains" matches `text` anywhere inside a message; absent means
   * the whole message has to match. */
  match?: "contains";
  /** Only applies to a chatter's first message in the chat. */
  firstMessageOnly?: boolean;
};

/** The shortest phrase (not counting spaces) a "contains" entry may
 * have. Mirrors autoBanMinContainsLength on the server. */
export const MIN_CONTAINS_LENGTH = 4;

/** An offer to add a message to the auto-ban list, raised once this
 * viewer has banned more than one chatter over it. */
export type AutoBanSuggestion = AutoBanScope & {
  id: string;
  text: string;
  /** How many different chatters have been banned over it so far. */
  count: number;
};

/** Auto-bans only apply to messages newer than this when they reach the
 * dashboard, so chat history replayed on connect (or after a deploy)
 * doesn't set off a round of bans for things said earlier. */
const MAX_MESSAGE_AGE_MS = 2 * 60 * 1000;

/** Folds case and whitespace so a message matches however it was
 * capitalized or spaced — and nothing looser, since a near match would
 * ban people for things the moderator never saw. Mirrors
 * normalizeAutoBanText in internal/server/autoban.go. */
export function normalizeBanText(text: string): string {
  return text.trim().split(/\s+/).join(" ").toLowerCase();
}

function scopeKey(scope: AutoBanScope): string {
  return `${scope.platform}:${scope.channel}`;
}

type State = {
  lists: Record<string, AutoBanEntry[]>;
  suggestions: AutoBanSuggestion[];
};

let state: State = { lists: {}, suggestions: [] };
const listeners = new Set<() => void>();

function setState(next: Partial<State>) {
  state = { ...state, ...next };
  for (const listener of listeners) listener();
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

function setList(scope: AutoBanScope, entries: AutoBanEntry[]) {
  setState({ lists: { ...state.lists, [scopeKey(scope)]: entries } });
}

function dropSuggestion(id: string) {
  setState({ suggestions: state.suggestions.filter((s) => s.id !== id) });
}

async function request(
  scope: AutoBanScope,
  path: string,
  method: string,
  body?: Record<string, unknown>,
): Promise<Response> {
  const base = `/api/autoban/${scope.platform}${path}`;
  const res = body
    ? await fetch(base, {
        method,
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ channel: scope.channel, ...body }),
      })
    : await fetch(`${base}?${new URLSearchParams({ channel: scope.channel })}`, { method });
  if (!res.ok) {
    throw new Error((await res.text()).trim() || `auto-ban request failed: ${res.status}`);
  }
  return res;
}

async function loadAutoBanList(scope: AutoBanScope): Promise<void> {
  const res = await request(scope, "", "GET");
  const data = (await res.json()) as { entries: AutoBanEntry[] };
  setList(scope, data.entries ?? []);
}

/** Tells the server which message this viewer just banned `userIds`
 * over, and raises a suggestion if that's now happened for more than
 * one chatter. Fire-and-forget: the ban itself has already succeeded,
 * and losing this bookkeeping only delays the suggestion. */
export function noteBanMessage(scope: AutoBanScope, text: string, userIds: string[]): void {
  if (!normalizeBanText(text) || userIds.length === 0) return;
  request(scope, "/bans", "POST", { text, userIds })
    .then(async (res) => {
      const data = (await res.json()) as { count: number; suggest: boolean };
      if (!data.suggest) return;
      const id = `${scopeKey(scope)}:${normalizeBanText(text)}`;
      const suggestion: AutoBanSuggestion = { ...scope, id, text, count: data.count };
      setState({
        suggestions: [...state.suggestions.filter((s) => s.id !== id), suggestion],
      });
    })
    .catch((err) => console.warn("could not record the banned message", err));
}

/** Adds the suggested message to its auto-ban list. */
export async function acceptAutoBanSuggestion(suggestion: AutoBanSuggestion): Promise<void> {
  const res = await request(suggestion, "/entries", "POST", { text: suggestion.text });
  const data = (await res.json()) as { entries: AutoBanEntry[] };
  setList(suggestion, data.entries ?? []);
  dropSuggestion(suggestion.id);
}

/** Declines the suggestion for good: the server remembers, and won't
 * offer this message again. */
export async function declineAutoBanSuggestion(suggestion: AutoBanSuggestion): Promise<void> {
  await request(suggestion, "/dismissals", "POST", { text: suggestion.text });
  dropSuggestion(suggestion.id);
}

/** Hides the suggestion for now; banning over the same message again
 * brings it back. */
export function closeAutoBanSuggestion(suggestion: AutoBanSuggestion): void {
  dropSuggestion(suggestion.id);
}

/** Adds an entry by hand, rather than from a suggestion. Adding one
 * that's already there updates its first-message setting. */
export async function addAutoBanEntry(
  scope: AutoBanScope,
  entry: Pick<AutoBanEntry, "text" | "match" | "firstMessageOnly">,
): Promise<void> {
  const res = await request(scope, "/entries", "POST", entry);
  const data = (await res.json()) as { entries: AutoBanEntry[] };
  setList(scope, data.entries ?? []);
}

export async function removeAutoBanEntry(scope: AutoBanScope, entry: AutoBanEntry): Promise<void> {
  const res = await request(scope, "/entries", "DELETE", { text: entry.text, match: entry.match });
  const data = (await res.json()) as { entries: AutoBanEntry[] };
  setList(scope, data.entries ?? []);
}

export function useAutoBanSuggestions(): AutoBanSuggestion[] {
  return useSyncExternalStore(subscribe, () => state.suggestions);
}

const NO_ENTRIES: AutoBanEntry[] = [];

/** The signed-in viewer's auto-ban list for a channel, loaded from the
 * server when the channel changes. Empty while `enabled` is false. */
function useAutoBanList(scope: AutoBanScope, enabled: boolean): AutoBanEntry[] {
  const { platform, channel } = scope;
  const key = scopeKey(scope);

  useEffect(() => {
    if (!enabled || !channel) return;
    loadAutoBanList({ platform, channel }).catch((err) =>
      console.warn("could not load the auto-ban list", err),
    );
  }, [platform, channel, enabled]);

  const entries = useSyncExternalStore(subscribe, () => state.lists[key] ?? NO_ENTRIES);
  return enabled ? entries : NO_ENTRIES;
}

/** The fields useAutoBan needs from any platform's chat row. */
type AutoBanMessage = {
  seq: number;
  text: string;
  timestamp: number;
  deleted?: boolean;
  system?: boolean;
  mod: boolean;
  broadcaster: boolean;
};

type UseAutoBanOptions<M extends AutoBanMessage> = AutoBanScope & {
  /** Whether this viewer can moderate the chat at all. */
  enabled: boolean;
  messages: M[];
  /** Where the resulting ban is filed in the moderation action log:
   * the channel name, or the live chat ID on YouTube. */
  actionScope: string;
  target: (m: M) => { userId: string; username: string };
  ban: (m: M) => Promise<void>;
  unban: (m: M) => Promise<void>;
  /** Further messages to leave alone, beyond the ones this never acts
   * on (moderators, the broadcaster, deleted and system rows). */
  isEligible?: (m: M) => boolean;
  onError: (message: string) => void;
};

/** useAutoBan enforces the viewer's auto-ban list for one chat: when a
 * new message matches an entry, its sender is banned through the same
 * call a manual ban makes, and the ban gets the usual Undo toast.
 *
 * It runs in the dashboard rather than on the server, so it only acts
 * while a dashboard is open — which is also the only time chat is being
 * relayed at all. Returns the list, for AutoBanListPanel.
 *
 * An entry matches a whole message, or (match "contains") a phrase
 * anywhere in one, in both cases ignoring case and spacing. */
export function useAutoBan<M extends AutoBanMessage>(options: UseAutoBanOptions<M>): AutoBanEntry[] {
  const { platform, channel, enabled, messages } = options;
  const entries = useAutoBanList({ platform, channel }, enabled);
  const rules = useMemo(
    () => entries.map((e) => ({ ...e, key: normalizeBanText(e.text) })).filter((e) => e.key),
    [entries],
  );

  // Kept in a ref so callbacks recreated every render don't re-run the
  // matching effect below.
  const optionsRef = useRef(options);
  useEffect(() => {
    optionsRef.current = options;
  });

  // The seq of the newest message already checked. Only messages past
  // it are considered, so adding an entry never reaches back to ban for
  // messages that were already on screen.
  const lastSeq = useRef(0);
  // Chatters already auto-banned in this chat: one ban each, even if
  // several of their messages match, and no re-ban after an Undo.
  const handled = useRef(new Set<string>());

  useEffect(() => {
    lastSeq.current = 0;
    handled.current = new Set();
  }, [platform, channel]);

  useEffect(() => {
    const newest = messages[messages.length - 1];
    if (!newest) {
      lastSeq.current = 0;
      return;
    }
    // seq restarts when the chat log is rebuilt.
    const from = newest.seq < lastSeq.current ? 0 : lastSeq.current;
    lastSeq.current = newest.seq;
    if (!enabled || rules.length === 0) return;

    const opts = optionsRef.current;
    const now = Date.now();
    for (let i = messages.length - 1; i >= 0 && messages[i].seq > from; i--) {
      const m = messages[i];
      if (m.system || m.deleted || m.mod || m.broadcaster) continue;
      if (now - m.timestamp > MAX_MESSAGE_AGE_MS) continue;
      if (opts.isEligible && !opts.isEligible(m)) continue;
      const text = normalizeBanText(m.text);
      const matching = rules.filter((r) =>
        r.match === "contains" ? text.includes(r.key) : text === r.key,
      );
      if (matching.length === 0) continue;

      const { userId, username } = opts.target(m);
      if (handled.current.has(userId)) continue;
      // A first-message entry only counts if this is the chatter's
      // opener — as far as this dashboard can tell, which is the chat
      // it currently holds (system rows are notices, not messages).
      if (matching.every((r) => r.firstMessageOnly)) {
        const spokeBefore = messages
          .slice(0, i)
          .some((prior) => !prior.system && opts.target(prior).userId === userId);
        if (spokeBefore) continue;
      }
      handled.current.add(userId);

      opts
        .ban(m)
        .then(() =>
          recordBan(
            { platform: opts.platform, scope: opts.actionScope, userId, username, auto: true },
            "ban",
            () => opts.unban(m),
          ),
        )
        .catch((err) =>
          opts.onError(
            `Auto-ban of ${username} failed: ${err instanceof Error ? err.message : "ban failed"}`,
          ),
        );
    }
  }, [messages, rules, enabled]);

  return entries;
}
