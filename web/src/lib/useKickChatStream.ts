import { useCallback, useEffect, useState } from "react";
import type { KickChatMessage } from "./kickApi";
import {
  clearNotifications,
  noticeIdentity,
  pushNotification,
  type NoticeMeta,
} from "./notificationsStore";

const MAX_MESSAGES = 1000;

export type KickDisplayMessage = KickChatMessage & {
  deleted?: boolean;
  system?: boolean;
  /** Monotonically increasing arrival order, stamped by pushCapped —
   * see the matching field on DisplayMessage in useChatStream.ts for
   * why this exists instead of using a message's position in the
   * array for the chat log's alternating row background. */
  seq: number;
};

/** Mirrors kickBannedDTO in internal/server/handlers_kick.go. */
type KickBannedEvent = {
  id: string;
  channel: string;
  userId: number;
  username: string;
  moderator?: string;
  reason?: string;
  durationMinutes?: number;
  timestamp: number;
};

function banNoticeText(banned: KickBannedEvent): string {
  const who = banned.username || "a chatter";
  const action = banned.durationMinutes
    ? `was timed out for ${formatMinutes(banned.durationMinutes)}`
    : "was banned";
  const by = banned.moderator ? ` by ${banned.moderator}` : "";
  const reason = banned.reason ? ` (${banned.reason})` : "";
  return `${who} ${action}${by}${reason}`;
}

/** A single gift or a batch gifted at once — just the gifter and how
 * many, never who each one went to (see giftSubDTO in
 * internal/server/handlers_chat.go). */
type GiftSubEvent = NoticeMeta & {
  channel: string;
  displayName: string;
  count: number;
};

/** Kicks (Kick's virtual currency) spent in the channel — mirrors
 * kicksGiftedDTO in internal/server/handlers_kick.go. */
type KicksGiftedEvent = NoticeMeta & {
  channel: string;
  displayName: string;
  amount: number;
  giftName?: string;
  message?: string;
};

function pushCapped(
  list: KickDisplayMessage[],
  next: Omit<KickDisplayMessage, "seq">,
): KickDisplayMessage[] {
  const seq = (list[list.length - 1]?.seq ?? 0) + 1;
  const trimmed = list.length >= MAX_MESSAGES ? list.slice(1) : list;
  return [...trimmed, { ...next, seq }];
}

function formatMinutes(minutes: number): string {
  if (minutes >= 1440) return `${Math.round(minutes / 1440)}d`;
  if (minutes >= 60) return `${Math.round(minutes / 60)}h`;
  return `${minutes}m`;
}

/** useKickChatStream opens a server-sent-events connection to
 * /api/kick/chat/stream for `channel`. The server replays recent
 * messages and ban notices on every (re)connect, so both are
 * de-duplicated by ID here. Kick has no server-pushed event
 * for a single message being deleted (unlike Twitch's CLEARMSG), so
 * `markDeleted` lets the caller reflect its own successful delete calls
 * optimistically; a ban/timeout still arrives as a real "banned" event
 * from Kick's webhook and is reflected for every viewer. */
export function useKickChatStream(channel: string | null) {
  const [messages, setMessages] = useState<KickDisplayMessage[]>([]);
  const [connected, setConnected] = useState(false);

  useEffect(() => {
    setMessages([]);
    setConnected(false);
    clearNotifications("kick");
    if (!channel) {
      return;
    }

    const source = new EventSource(
      `/api/kick/chat/stream?channel=${encodeURIComponent(channel)}`,
    );
    source.onopen = () => setConnected(true);
    source.onerror = () => setConnected(false);

    source.addEventListener("message", (event) => {
      const msg = JSON.parse((event as MessageEvent).data) as KickChatMessage;
      setMessages((prev) =>
        prev.some((m) => m.id === msg.id) ? prev : pushCapped(prev, msg),
      );
    });

    source.addEventListener("banned", (event) => {
      const banned = JSON.parse((event as MessageEvent).data) as KickBannedEvent;
      const noticeId = `notice-${banned.id}`;
      setMessages((prev) => {
        // For a timeout, only messages sent up to it: once it expires
        // the user can chat again, and those later messages should
        // stay (relevant when this is a replayed notice).
        const withDeletions = prev.map((m) =>
          !m.system &&
          m.userId === banned.userId &&
          (!banned.durationMinutes || m.timestamp <= banned.timestamp)
            ? { ...m, deleted: true }
            : m,
        );
        if (prev.some((m) => m.id === noticeId)) return withDeletions;
        const notice: Omit<KickDisplayMessage, "seq"> = {
          id: noticeId,
          channel: banned.channel,
          text: banNoticeText(banned),
          username: "",
          userId: 0,
          color: "",
          mod: false,
          subscriber: false,
          broadcaster: false,
          badges: [],
          timestamp: banned.timestamp || Date.now(),
          system: true,
        };
        return pushCapped(withDeletions, notice);
      });
    });

    source.addEventListener("giftsub", (event) => {
      const gift = JSON.parse((event as MessageEvent).data) as GiftSubEvent;
      pushNotification({
        ...noticeIdentity("kick-giftsub", gift, gift.displayName),
        platform: "kick",
        kind: "giftsub",
        channel: gift.channel,
        text: `${gift.displayName || "Someone"} gifted ${gift.count} sub${gift.count === 1 ? "" : "s"}!`,
      });
    });

    source.addEventListener("kicksgifted", (event) => {
      const kicks = JSON.parse((event as MessageEvent).data) as KicksGiftedEvent;
      const amountText = `${kicks.amount.toLocaleString()} Kick${kicks.amount === 1 ? "" : "s"}`;
      const giftText = kicks.giftName ? ` (${kicks.giftName})` : "";
      const messageText = kicks.message ? `: "${kicks.message}"` : "";
      pushNotification({
        ...noticeIdentity("kick-kicksgifted", kicks, kicks.displayName),
        platform: "kick",
        kind: "kicksgifted",
        channel: kicks.channel,
        text: `${kicks.displayName || "Someone"} spent ${amountText}${giftText}${messageText}`,
      });
    });

    return () => {
      source.close();
    };
  }, [channel]);

  const markDeleted = useCallback((messageId: string) => {
    setMessages((prev) =>
      prev.map((m) => (m.id === messageId ? { ...m, deleted: true } : m)),
    );
  }, []);

  return { messages, connected, markDeleted };
}
