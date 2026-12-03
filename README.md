# multi-stream-moderation
Locally run application for moderating chat from multiple streams in a single place.

## Stack

- **Backend**: Go (`cmd/server`, `internal/server`) — plain `net/http`, no framework.
- **UI**: Node.js / React / TypeScript via Vite (`web/`).

## Getting started

1. Create a Twitch app at https://dev.twitch.tv/console/apps to get a
   Client ID and Client Secret. Add
   `http://localhost:8080/api/auth/twitch/callback` as an OAuth Redirect
   URL.
2. Export the credentials before running the server:

   ```sh
   export TWITCH_CLIENT_ID=...
   export TWITCH_CLIENT_SECRET=...
   ```

```sh
make install   # npm install for the UI
make dev       # runs the Go API (:8080) and the Vite dev server (:5173) together
```

Open **http://localhost:5173** (not `127.0.0.1` — the Twitch OAuth
callback lands on `:8080`, and the session cookie is only shared back to
the UI dev server because both share the `localhost` hostname) — the UI
dev server proxies `/api/*` requests to the Go server.

Click "Connect Twitch account" to authorize, then pick a channel you
moderate (or type any channel name) to watch its chat live. Each message
from a channel you moderate shows Delete / Timeout / Ban controls, unless
it's from the broadcaster or (for a regular moderator) another moderator
— matching what Twitch itself allows. A text box under the chat log lets
you send messages back, as yourself, to any channel you're watching.
Messages are also decorated when relevant: a reply shows the parent
message it's threaded to, a chatter posting a "chat intro" is tagged
"intro", and an incoming raid gets its own highlighted banner row. If
you're signed in as the channel's own broadcaster, an "Edit stream info"
menu at the top of the panel lets you update the title and
category/game — Twitch only allows the broadcaster themselves to do
this (not a moderator, even one who can otherwise moderate the
channel), so the menu is hidden for anyone else.

Clicking any chatter's name opens a **user card** under that message,
with their recent messages in the panel, every ban/timeout/unban you've
made on them this session, and the Delete / Timeout / Ban controls plus
an **Unban** button (which also ends a timeout early). Twitch and
YouTube cards also show when the account was created; Kick's API
doesn't expose that. Every ban or timeout you make, on any platform,
also pops up an **Undo** toast for 10 seconds.

Chat is read over [EventSub](https://dev.twitch.tv/docs/chat/irc-migration/)
(a WebSocket subscribed to `channel.chat.message` and friends), not the
now-deprecated Twitch IRC — one EventSub session is opened per browser
tab watching a channel, the same way this app used to open one IRC
connection per tab. The practical differences from the old IRC-based
version:

- Watching chat now requires being signed in (EventSub always reads
  "as" a specific user; there's no anonymous read the way IRC had). The
  UI already required signing in before showing a chat panel at all, so
  this isn't a visible change.
- EventSub has no direct equivalent of IRC's "first message in this
  channel ever" flag; the "intro" tag above is the closest available
  signal (Twitch's separate, opt-in "chat intro" feature), not literally
  "this chatter has never spoken here before".
- The event that fires when a chatter's messages are cleared (ban or
  timeout) no longer says which one it was or for how long — the system
  notice for it is worded generically ("removed from chat") instead of
  distinguishing "banned" from "timed out for Xm" the way it used to.

> If you connected before any of the scopes below were added, sign out
> and reconnect once — a session only carries the scopes it was
> originally authorized with, so anything needing a newer one 401s until
> you do.

### Kick

Kick chat lives in its own panel next to Twitch's, with the same Delete /
Timeout / Ban controls (Kick's own moderation rules apply the same way:
no acting on the broadcaster, and a regular moderator can't act on
another moderator) and the same text box for sending messages back.
Replies are decorated the same way as Twitch's, showing the parent
message they're threaded to — Kick's chat webhook doesn't carry a chat
intro flag or a raid/host event the way Twitch's chat feed does, so
those two decorations are Twitch-only. Kick's own broadcaster
also gets the same "Edit stream info" menu at the top of the panel for
updating the title and category — Kick's update endpoint identifies the
channel purely from the access token, so it can likewise only ever act
on the signed-in user's own channel, never one they merely moderate.
Kick chat works differently under the hood, though, because
Kick's official API has no endpoint for *reading* chat — only sending,
deleting, and moderating. Live messages only arrive via a **webhook**,
which means:

- This server's `/api/kick/webhook` endpoint must be reachable from the
  public internet so Kick can deliver events to it. For local dev, run a
  tunnel (e.g. `ngrok http 8080` or `cloudflared tunnel --url
  http://localhost:8080`) and use the HTTPS URL it gives you.
- Signing in to Kick is required just to *watch* chat, unlike Twitch's
  anonymous read — subscribing to a channel's events needs your own
  Kick OAuth token.
- There's no "channels I moderate" listing (Kick's API doesn't expose
  one), so the channel picker only offers your own channel as a
  one-click pick; anything else is typed in manually.

Below the Kick chat panel, a **Repeated messages** panel appears
whenever 2+ different chatters send the exact same message (trimmed,
case-insensitive) within a 5-minute window — a common raid/copypasta
pattern — with Delete all / Timeout all / Ban all buttons that act on
every message or sender in that group at once. It's computed entirely
client-side from the messages already streaming into the panel, so it
only sees spam that happens while you're watching, and it never groups
the broadcaster's messages or (for a regular moderator) other
moderators'.

Setup:

1. Create a Kick app at https://kick.com/settings/developer. Add
   `http://localhost:8080/api/auth/kick/callback` as its redirect URL.
2. In the same app's settings, turn on "Enable Webhooks" and set the
   webhook URL to `<your tunnel's HTTPS URL>/api/kick/webhook`.
3. Export the credentials:

   ```sh
   export KICK_CLIENT_ID=...
   export KICK_CLIENT_SECRET=...
   ```

If you skip the tunnel/webhook setup, Twitch still works fully — Kick's
panel just won't receive any messages (the "Connect Kick account" step
still works either way).

### YouTube

YouTube live chat gets its own third panel, with the same Delete /
Timeout / Ban controls (no acting on the broadcaster, and a regular
moderator can't act on another moderator) and the same text box for
sending messages back. A few things work differently here too:

- A YouTube **channel** doesn't have one persistent chat the way a
  Twitch/Kick channel does — each individual broadcast has its own. So
  instead of picking a channel, you either watch your own current live
  stream (one click, if you're live) or paste a live stream's URL or
  video ID.
- YouTube's Data API has no push mechanism for chat (no IRC, no
  webhooks) — this app polls `liveChatMessages.list` server-side on your
  behalf and relays new messages over the same SSE mechanism the other
  two panels use. It also means, unlike Twitch's CLEARMSG or Kick's ban
  webhook, this app gets no signal when a message is deleted or a user
  banned from elsewhere — the panel only reflects moderation actions you
  take from it.
- Signing in is required just to watch, like Kick (there's no anonymous
  read).
- Super Chats, Super Stickers, new/upgraded memberships, member
  milestones and gifted memberships go to the shared notifications feed
  alongside Twitch and Kick events. A Super Chat's comment also stays in
  the chat log, highlighted, so it can still be moderated.
- Unban/Undo only works for bans and timeouts made from this app since
  the server last started: YouTube can only lift a ban by the ID it
  returned when the ban was made, and has no way to list a chat's bans.
- The default free quota is 10,000 units/day; each poll costs ~1 unit
  and this app polls every 2-15 seconds (YouTube tells it the interval),
  so normal use for a personal moderation tool comfortably fits.

Setup:

1. In the [Google Cloud Console](https://console.cloud.google.com/),
   create a project (or use an existing one), enable the **YouTube Data
   API v3**, and create an **OAuth client ID** (Web application) under
   *APIs & Services → Credentials*. Add
   `http://localhost:8080/api/auth/youtube/callback` as an authorized
   redirect URI.
2. On the *OAuth consent screen*, add your own Google account as a test
   user (unless/until you publish the app) — otherwise Google will
   refuse to let it sign you in.
3. Export the credentials:

   ```sh
   export YOUTUBE_CLIENT_ID=...
   export YOUTUBE_CLIENT_SECRET=...
   ```

Twitch and Kick both work fully without any of this — YouTube's panel
just shows "Connect YouTube account" until it's configured.

### Staying signed in across restarts

Once authorized, the server persists your session (including the Twitch
access/refresh tokens), encrypted, to a file — by default
`sessions.enc` under your OS user config directory (e.g.
`~/.config/multi-stream-moderation/` on Linux). Restarting `make dev` /
`make run` reloads it, refreshing the access token automatically if it
has expired, so you won't be sent back through the Twitch login each
time. Override the location with `SESSION_STORE_FILE`, or delete the
file (or hit "Sign out" in the UI) to force a fresh login. Kick and
YouTube sessions work the same way, each in their own file
(`kick-sessions.enc` / `youtube-sessions.enc` by default, override with
`KICK_SESSION_STORE_FILE` / `YOUTUBE_SESSION_STORE_FILE`) and their own
cookie, so signing out of one platform doesn't affect the others.

### Chat history across restarts

On shutdown (Ctrl+C, or the `SIGTERM` a deploy sends) the server writes
the recent chat it's holding for each channel — and the subs, gifts,
raids and other events behind the notifications window — to
`chat-history.json`, next to the session store, and reads it back on
startup, so a redeploy doesn't leave every open dashboard reloading
into empty windows.
It isn't encrypted: it only holds chat that was already public in the
channel. Override the location with `CHAT_HISTORY_FILE`.

### Recording Kick chat for spam analysis

Off by default. Set `CHAT_RECORD_DAYS` to a number of days and the
server keeps a running record of every Kick chat message it relays,
along with the bans, timeouts, unbans and deletions made in those
channels (and, for a ban made from this app, which message it was made
from), so spam that rewords itself every time (which the auto-ban
list's exact matching can't catch) can be studied and learned from:
messages from chatters who were then banned are the examples of spam,
everyone else's are the examples of normal chat.

The record is one JSON object per line, one file per UTC day, in
`chat-record/` next to the session store (override with
`CHAT_RECORD_DIR`). Files older than `CHAT_RECORD_DAYS` are deleted,
and so are the oldest ones whenever the whole record passes
`CHAT_RECORD_MAX_MB` (500 by default; 0 for no limit). Only Kick is
recorded, and only channels someone has open in a dashboard, since
that is the only chat this server receives. Like `chat-history.json`
it isn't encrypted. Turning the setting off stops recording but leaves
existing files in place; delete the directory to remove them.

### Possible-bot flag (Kick, on trial)

Some Kick spam bots open with a friendly greeting that's worded
differently nearly every time, then post their pitch a second later.
The Kick panel flags an account as a possible bot from that first
message, by scoring several weak signals together: a chatter with no
earlier messages and no badges, a generated-looking name (words then a
run of digits), a message that opens with a greeting, ends with an
emoji and compliments the stream, and arrival on the bots' roughly
35-minute schedule. The scoring is in `web/src/lib/botSuspicion.ts`.

A flagged chatter gets a "bot?" tag and a one-click **Ban** button on
their messages, and a row in the "Possible bots" section under the
chat, which also has **Not a bot** to clear a false alarm.

It never bans by itself. While Kick chat recording is on (below), every
flag and every "Not a bot" is written to the record alongside the bans,
so how often the flag is right can be measured before it's allowed to
act.

### Auto-ban list

Banning a chatter from a message's user card (or with "Ban all" on a
group of repeated messages) records which message the ban was for. Once
you've banned more than one chatter over the same message, the app
offers to add it to that channel's auto-ban list; from then on, anyone
who posts that exact message (ignoring case and spacing) is banned
automatically, with the usual Undo toast.

The list lives in the "Auto-ban list" section under each chat panel,
where entries can be removed and added by hand — one per line, so a
batch of stock spam lines can be pasted in at once. A hand-added entry
can also:

- **Match anywhere in a message**, for a phrase or a site name that
  turns up inside otherwise varying text (at least 4 characters).
- **Apply only to a chatter's first message**, for lines that are
  harmless from a regular but a giveaway as an opener, like a spam
  bot's stock greeting. "First" means first in the chat the dashboard
  is currently holding (up to the last 1000 messages), not first ever.

Lists are kept per signed-in account and channel in `auto-ban.json`,
next to the session store (override with `AUTOBAN_FILE`). The bans are
issued by your open dashboard, with your own moderator access, so they
only happen while you have the dashboard open on that channel.
Moderators and the broadcaster are never auto-banned.

## Security: BFF (Backend-For-Frontend) token handling

The browser never sees a Twitch, Kick, or YouTube access/refresh token —
it only ever holds an opaque session cookie (one per platform), and
every API call to those platforms (including OAuth token
exchange/refresh and moderation actions) happens inside
`internal/server`, using the client secret and tokens that stay
server-side. This is the standard BFF pattern for OAuth in a browser
app, and it's what makes each of the following meaningful:

- **Session cookie**: `HttpOnly` (JavaScript, and so XSS, can't read
  it), `SameSite=Lax` (not sent on cross-site requests, which covers
  CSRF for the state-changing endpoints), and `Secure` whenever the
  server is configured for HTTPS (auto-detected from
  `TWITCH_REDIRECT_URL`, or set explicitly with `COOKIE_SECURE`).
- **At-rest encryption**: the session store (see above) is AES-256-GCM
  encrypted, not plain JSON. The key lives in a separate file
  (`session.key`, `0600`, generated on first run) next to the store, so
  a leak of just the session file — e.g. it ending up in a broader
  backup or sync location that the key file doesn't — isn't enough on
  its own to recover a token. Set `SESSION_ENCRYPTION_KEY` (a
  base64-encoded 32-byte key) to supply your own instead. This protects
  against the file being read out from under the running server; it's
  not a substitute for restricting who can access the machine at all —
  an attacker with control of the process (or root) can always reach
  the keys the process itself holds in memory.
- **CORS**: closed by default (no `Access-Control-Allow-Origin` header
  at all). The documented dev setup (Vite's proxy) and the production
  setup (this server serving the built UI) both reach the API
  same-origin, where CORS doesn't apply, so there's normally nothing to
  configure. Only set `ALLOWED_ORIGIN` if you genuinely serve the UI
  from a different origin than this server.

## Production build

```sh
make build     # builds web/dist, then bin/server
make run       # builds and runs bin/server, which serves web/dist directly on :8080
```

## Docker

The `Dockerfile` builds a single multi-arch image (Go API + built UI,
served as one binary) using [`docker buildx`](https://docs.docker.com/build/building/multi-platform/) —
a plain `docker build` can't produce it, since the Dockerfile relies on
buildx-only features (`--platform=$BUILDPLATFORM` cross-compilation,
build cache mounts). The Makefile targets below always invoke
`docker buildx build` for you.

```sh
make docker-build-local   # build for your machine only, load into Docker to test
make docker-build         # validate the multi-arch build (linux/amd64 + linux/arm64)
make docker-push          # build multi-arch and push to Docker Hub (docker login first)
```

Each one applies two tags in the same build (buildx builds once, tags
twice — not two separate builds): the moving `DOCKER_TAG` below, and an
immutable, date-coded `DOCKER_DATE_TAG` (`YYYY.MM.DD`, UTC), so you can
always pin to a specific day's build even after `latest` moves on.

All three accept overrides, e.g.:

```sh
make docker-push DOCKER_IMAGE=youruser/multi-stream-moderation DOCKER_TAG=v1.0.0
```

| Variable           | Default                              |
| ------------------ | ------------------------------------- |
| `DOCKER_IMAGE`      | `changeme/multi-stream-moderation` — set this to your own Docker Hub repo |
| `DOCKER_TAG`        | `latest` |
| `DOCKER_DATE_TAG`   | today's date, e.g. `2026.09.01` — override if you need a second same-day build to get its own tag |
| `DOCKER_PLATFORMS`  | `linux/amd64,linux/arm64` |

A multi-arch result can't be loaded into your local Docker image store
(only pushed, or built one platform at a time) — `docker-build` only
proves the build succeeds on every platform; use `docker-build-local` to
actually run one.

The image runs as a non-root user on a minimal (`distroless`) base and
reads the same environment variables documented above (`TWITCH_CLIENT_ID`,
`KICK_CLIENT_ID`, `YOUTUBE_CLIENT_ID`, etc. — see `docker run --env-file`).
Session stores default to `/data` inside the container; mount a volume
there to keep users signed in across container restarts:

```sh
docker run -p 8080:8080 --env-file .env -v msm-data:/data changeme/multi-stream-moderation
```

## Layout

```
cmd/server/        entrypoint
internal/server/    HTTP routes and handlers: Twitch OAuth/chat/moderation (auth.go,
                     twitch_*.go, handlers_*.go), Kick OAuth/moderation/webhooks
                     (kick_*.go, handlers_kick.go), and YouTube OAuth/moderation/
                     polling (youtube_*.go, handlers_youtube.go)
internal/twitch/     Twitch chat EventSub WebSocket client
web/                 Vite + React + TypeScript UI (Twitch, Kick, and YouTube
                     components/lib are separate; App.tsx renders them as three
                     independent panels)
Dockerfile           multi-arch (buildx) image: builds web/dist and the Go binary,
                     runs them as one non-root distroless container
```
