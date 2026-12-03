import { useSyncExternalStore } from "react";
import type { ChatFragment } from "./chatDecorations";

const MAX_NOTIFICATIONS = 200;

export type PlatformNotificationKind =
  | "sub"
  | "giftsub"
  | "watchstreak"
  | "kicksgifted"
  | "cheer"
  | "raid"
  | "superchat"
  | "membership";

/** One "money/support" event — a sub, gift, watch streak, Kicks spend,
 * Bits cheer, Super Chat/Sticker, YouTube membership, or incoming raid
 * — from any connected platform, combined
 * into a single feed
 * (see NotificationsPanel) instead of interleaved into that platform's
 * own chat log. Platform-specific hooks (useChatStream,
 * useKickChatStream) format `text` themselves and hand it to
 * pushNotification; this module just fans it out to whoever's
 * subscribed. */
export type PlatformNotification = {
  id: string;
  platform: "twitch" | "kick" | "youtube";
  kind: PlatformNotificationKind;
  channel: string;
  text: string;
  /** A chat message the viewer attached to the event (a resub note, a
   * shared watch-streak message), shown quoted after `text`. Kept
   * separate, with its fragment breakdown, so the panel can render its
   * emotes inline the way the chat logs do. */
  message?: string;
  messageFragments?: ChatFragment[];
  timestamp: number;
};

/** What the server stamps on every event behind a notification (see
 * noticeMeta in internal/server/notice_history.go): an ID that's the
 * same each time the event is replayed, and when it actually happened.
 * Both absent from a server too old to send them. */
export type NoticeMeta = {
  eventId?: string;
  eventTime?: number;
};

/** The `id` and `timestamp` for a notification built from a server
 * event: the server's own where it sent them, so a notice replayed on
 * reconnect — or restored after a deploy — is recognized as one already
 * showing and keeps its original time. */
export function noticeIdentity(
  prefix: string,
  meta: NoticeMeta,
  fallbackKey: string,
): { id: string; timestamp: number } {
  return {
    id: meta.eventId ? `${prefix}-${meta.eventId}` : `${prefix}-${Date.now()}-${fallbackKey}`,
    timestamp: meta.eventTime || Date.now(),
  };
}

let notifications: PlatformNotification[] = [];
const listeners = new Set<() => void>();

function emit() {
  for (const listener of listeners) listener();
}

export function pushNotification(notification: PlatformNotification) {
  // A platform that replays recent events on reconnect (YouTube's hub)
  // sends the same event ID again; show it once.
  if (notifications.some((n) => n.id === notification.id)) return;
  // Kept in time order rather than arrival order: after a reload each
  // platform replays its history in turn, which would otherwise group
  // the feed by platform instead of interleaving it.
  const next = [...notifications, notification];
  const last = notifications[notifications.length - 1];
  if (last && notification.timestamp < last.timestamp) {
    next.sort((a, b) => a.timestamp - b.timestamp);
  }
  notifications = next.length > MAX_NOTIFICATIONS ? next.slice(-MAX_NOTIFICATIONS) : next;
  emit();
}

/** Clears every queued notification for `platform` — call this when
 * that platform's chat connection resets (channel changed, stream
 * torn down), so a combined feed spanning multiple platforms doesn't
 * keep showing entries from a channel that's no longer open. */
export function clearNotifications(platform: PlatformNotification["platform"]) {
  notifications = notifications.filter((n) => n.platform !== platform);
  emit();
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

function getSnapshot() {
  return notifications;
}

/** useNotifications subscribes a component to the combined
 * notification feed across every connected platform. */
export function useNotifications(): PlatformNotification[] {
  return useSyncExternalStore(subscribe, getSnapshot);
}
