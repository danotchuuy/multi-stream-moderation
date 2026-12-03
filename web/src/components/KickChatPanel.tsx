import { useState } from "react";
import { useKickChatStream, type KickDisplayMessage } from "../lib/useKickChatStream";
import { useKickSpamGroups } from "../lib/useKickSpamGroups";
import { useAutoScroll } from "../lib/useAutoScroll";
import { formatClockTime } from "../lib/formatTime";
import { useShowTimestamps } from "../lib/settingsStore";
import {
  banKickChatter,
  fetchKickChatEmotes,
  sendKickChatMessage,
  unbanKickChatter,
} from "../lib/kickApi";
import { noteBanMessage, useAutoBan } from "../lib/autoBan";
import type { BotSuspect } from "../lib/botSuspicion";
import { recordBan } from "../lib/moderationActionsStore";
import { useKickBotSuspects } from "../lib/useKickBotSuspects";
import { KickBotSuspectsPanel } from "./KickBotSuspectsPanel";
import { AutoBanListPanel } from "./AutoBanListPanel";
import { KickModerationControls } from "./KickModerationControls";
import { KickSpamGroupsPanel } from "./KickSpamGroupsPanel";
import { ChatBadges } from "./ChatBadges";
import { ChatMessageText } from "./ChatMessageText";
import { ChatComposer, type ReplyTarget } from "./ChatComposer";
import { UserCard } from "./UserCard";
import { KickChannelInfoMenu } from "./KickChannelInfoMenu";

type Props = {
  channel: string;
  canModerate: boolean;
  viewerIsBroadcaster: boolean;
  onChangeChannel: () => void;
};

export function canModerateMessage(
  m: KickDisplayMessage,
  viewerIsBroadcaster: boolean,
): boolean {
  if (m.deleted) return false;
  return canModerateSender(m, viewerIsBroadcaster);
}

/** Like canModerateMessage, but still true once the message is deleted
 * — a deleted message is often exactly when its sender needs an Unban. */
function canModerateSender(m: KickDisplayMessage, viewerIsBroadcaster: boolean): boolean {
  if (m.system) return false;
  if (m.broadcaster) return false;
  if (m.mod && !viewerIsBroadcaster) return false;
  return true;
}

/** A reply needs a real message to thread under, so system notices and
 * already-deleted messages aren't reply targets. */
function canReplyToMessage(m: KickDisplayMessage): boolean {
  return !m.system && !m.deleted;
}

export function KickChatPanel({
  channel,
  canModerate,
  viewerIsBroadcaster,
  onChangeChannel,
}: Props) {
  const { messages, connected, markDeleted } = useKickChatStream(channel);
  const spamGroups = useKickSpamGroups(messages, viewerIsBroadcaster);
  const [actionError, setActionError] = useState<string | null>(null);
  const [replyTo, setReplyTo] = useState<ReplyTarget | null>(null);
  // Which message's user card (if any) is currently open — toggled by
  // clicking that message's username, one at a time. The card holds the
  // moderation controls, so they're never all shown at once.
  const [openCardFor, setOpenCardFor] = useState<string | null>(null);
  const { ref: chatLogRef, onScroll } = useAutoScroll(messages);
  const { suspects, dismiss: dismissSuspect } = useKickBotSuspects(channel, messages, canModerate);
  const openSuspects = [...suspects.values()].filter((s) => !s.banned);
  const [banningSuspect, setBanningSuspect] = useState<number | null>(null);

  // The one-click ban offered on a flagged chatter, from the chat log
  // or the "Possible bots" panel. Same call, Undo toast and bookkeeping
  // as a ban from the user card.
  const banSuspect = async (suspect: BotSuspect<number>) => {
    setBanningSuspect(suspect.userId);
    try {
      await banKickChatter(channel, suspect.userId, suspect.username, undefined, {
        id: suspect.messageId,
        text: suspect.text,
      });
      recordBan(
        { platform: "kick", scope: channel, userId: String(suspect.userId), username: suspect.username },
        "ban",
        () => unbanKickChatter(channel, suspect.userId),
      );
      noteBanMessage({ platform: "kick", channel }, suspect.text, [String(suspect.userId)]);
    } catch (err) {
      setActionError(err instanceof Error ? err.message : "ban failed");
    } finally {
      setBanningSuspect(null);
    }
  };

  const autoBanEntries = useAutoBan({
    platform: "kick",
    channel,
    enabled: canModerate,
    messages,
    actionScope: channel,
    target: (m) => ({ userId: String(m.userId), username: m.username }),
    ban: (m) =>
      banKickChatter(channel, m.userId, m.username, undefined, { id: m.id, text: m.text }),
    unban: (m) => unbanKickChatter(channel, m.userId),
    onError: setActionError,
  });
  const showTimestamps = useShowTimestamps();

  return (
    <>
      <div className="card chat-panel kick-panel">
        <header className="chat-header">
          <div>
            <h2>
              {channel} <span className="platform-badge kick-badge">Kick</span>
            </h2>
            <span className={`status ${connected ? "connected" : "connecting"}`}>
              {connected ? "connected" : "connecting..."}
            </span>
          </div>
          <button className="link-button" onClick={onChangeChannel}>
            Change channel
          </button>
        </header>

        {viewerIsBroadcaster && <KickChannelInfoMenu channel={channel} />}

        {actionError && (
          <p className="error mod-error">
            {actionError}{" "}
            <button className="link-button" onClick={() => setActionError(null)}>
              dismiss
            </button>
          </p>
        )}

        <ul className="chat-log" ref={chatLogRef} onScroll={onScroll}>
          {messages.map((m, i) => (
            <li
              key={m.id || `${m.timestamp}-${i}`}
              className={[
                m.seq % 2 === 1 ? "chat-row-alt" : null,
                m.system ? "chat-system" : null,
                m.deleted ? "chat-deleted" : null,
              ]
                .filter(Boolean)
                .join(" ") || undefined}
            >
              {showTimestamps && (
                <span className="chat-timestamp">{formatClockTime(m.timestamp)}</span>
              )}
              {m.system ? (
                <span className="chat-text">{m.text}</span>
              ) : (
                <>
                  {m.reply && (
                    <span className="chat-reply-context">
                      ↩ replying to <strong>{m.reply.displayName || m.reply.username}</strong>:{" "}
                      {m.reply.text}
                    </span>
                  )}
                  <ChatBadges badges={m.badges} />
                  <button
                    type="button"
                    className="chat-user chat-user-button"
                    style={{ color: m.color || undefined }}
                    aria-expanded={openCardFor === m.id}
                    title="User card"
                    onClick={() => setOpenCardFor((cur) => (cur === m.id ? null : m.id))}
                  >
                    {m.username}
                  </button>
                  {suspects.has(m.userId) && !m.deleted && (
                    <>
                      <span
                        className="chat-tag chat-tag-bot"
                        title={`Possible bot: ${suspects.get(m.userId)!.reasons.join(", ")}`}
                      >
                        bot?
                      </span>
                      <button
                        type="button"
                        className="mod-button mod-button-danger chat-quick-ban"
                        disabled={banningSuspect === m.userId}
                        title={`Ban ${m.username}`}
                        onClick={() => banSuspect(suspects.get(m.userId)!)}
                      >
                        Ban
                      </button>
                    </>
                  )}
                  <span className="chat-text">
                    {m.deleted ? (
                      "message deleted"
                    ) : (
                      <ChatMessageText text={m.text} fragments={m.fragments} />
                    )}
                  </span>
                  {canReplyToMessage(m) && (
                    <button
                      type="button"
                      className="chat-reply-button"
                      aria-label="Reply"
                      title="Reply"
                      onClick={() => setReplyTo({ id: m.id, username: m.username, text: m.text })}
                    >
                      ↩
                    </button>
                  )}
                  {openCardFor === m.id && (
                    <UserCard
                      platform="kick"
                      scope={channel}
                      userId={String(m.userId)}
                      username={m.username}
                      color={m.color}
                      messages={messages.filter((x) => !x.system && x.userId === m.userId)}
                      controls={
                        canModerate && canModerateMessage(m, viewerIsBroadcaster) ? (
                          <KickModerationControls
                            channel={channel}
                            messageId={m.id}
                            messageText={m.text}
                            userId={m.userId}
                            username={m.username}
                            onError={setActionError}
                            onDeleted={markDeleted}
                          />
                        ) : undefined
                      }
                      unban={
                        canModerate && canModerateSender(m, viewerIsBroadcaster)
                          ? () => unbanKickChatter(channel, m.userId)
                          : undefined
                      }
                      onError={setActionError}
                      onClose={() => setOpenCardFor(null)}
                    />
                  )}
                </>
              )}
            </li>
          ))}
          {messages.length === 0 && (
            <li className="chat-empty">Waiting for messages...</li>
          )}
        </ul>

        <ChatComposer
          onSend={(message, replyToId) => sendKickChatMessage(channel, message, replyToId)}
          replyTo={replyTo}
          onCancelReply={() => setReplyTo(null)}
          fetchEmotes={() => fetchKickChatEmotes(channel)}
          formatEmoteForSend={(emote) => `[emote:${emote.id}:${emote.name}]`}
        />
      </div>

      {canModerate && (
        <KickSpamGroupsPanel
          channel={channel}
          groups={spamGroups}
          onDeleted={markDeleted}
          onError={setActionError}
        />
      )}

      <KickBotSuspectsPanel suspects={openSuspects} onBan={banSuspect} onDismiss={dismissSuspect} />

      {canModerate && (
        <AutoBanListPanel
          scope={{ platform: "kick", channel }}
          entries={autoBanEntries}
          onError={setActionError}
        />
      )}
    </>
  );
}
