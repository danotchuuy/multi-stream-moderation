/** Formats a chat message's arrival time as a locale-aware "hh:mm" for
 * display beside the message — never the date, since the log only ever
 * shows recent history. */
export function formatClockTime(timestamp: number): string {
  return new Date(timestamp).toLocaleTimeString([], {
    hour: "2-digit",
    minute: "2-digit",
  });
}

/** Formats a timeout's length compactly ("45s", "10m", "2h") for a
 * ban/timeout notice in a chat log. */
export function formatDuration(seconds: number): string {
  if (seconds >= 3600) return `${Math.round(seconds / 3600)}h`;
  if (seconds >= 60) return `${Math.round(seconds / 60)}m`;
  return `${seconds}s`;
}
