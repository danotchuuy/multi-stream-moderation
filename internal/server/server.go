// Package server wires up the HTTP API and (in production) serves the
// built UI as static files alongside it.
package server

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"google.golang.org/grpc"
)

// Config controls how the server is constructed.
type Config struct {
	// Port the HTTP server listens on.
	Port string
	// UIDistDir is the path to the built UI assets (web/dist after
	// `npm run build`). If the directory doesn't exist, static file
	// serving is skipped so the Go API can still run standalone behind
	// the Vite dev server during development.
	UIDistDir string

	// TwitchClientID and TwitchClientSecret identify this app to Twitch's
	// OAuth server (id.twitch.tv). Create an app at
	// https://dev.twitch.tv/console/apps to obtain them.
	TwitchClientID     string
	TwitchClientSecret string
	// TwitchRedirectURL is the OAuth callback URL registered for the app
	// above; it must exactly match one of the app's "OAuth Redirect URLs".
	TwitchRedirectURL string
	// SessionStoreFile is where authenticated sessions (including OAuth
	// access/refresh tokens) are persisted, encrypted, so restarting the
	// server doesn't force every user to reauthorize. Sessions are kept
	// in memory only if left empty.
	SessionStoreFile string
	// SessionEncryptionKey is a base64-encoded 32-byte AES-256 key used
	// to encrypt the session store at rest. If empty, a key is
	// generated on first run and cached next to SessionStoreFile.
	SessionEncryptionKey string
	// CookieSecure marks the session cookie Secure (HTTPS-only). Enable
	// it whenever the server is reachable over HTTPS; leave it false for
	// plain-HTTP local development, where a Secure cookie would simply
	// never be sent.
	CookieSecure bool
	// AllowedOrigin, if set, is the single origin (e.g.
	// "https://mod.example.com") allowed to make cross-origin,
	// credentialed requests to the API. Leave empty unless the UI is
	// genuinely served from a different origin than this server — the
	// documented dev setup (Vite's proxy) and the production setup
	// (this server serving the built UI) both talk to the API
	// same-origin and need no CORS grant at all.
	AllowedOrigin string

	// KickClientID and KickClientSecret identify this app to Kick's
	// OAuth server (id.kick.com). Create an app at
	// https://kick.com/settings/developer to obtain them.
	KickClientID     string
	KickClientSecret string
	// KickRedirectURL is the OAuth callback URL registered for the app
	// above; it must exactly match the app's configured redirect URL.
	KickRedirectURL string
	// KickSessionStoreFile is where authenticated Kick sessions are
	// persisted, encrypted — the Kick equivalent of SessionStoreFile.
	// Kept as a separate file (and separate cookie) from the Twitch
	// session store so the two integrations can't interfere with each
	// other, but reuses the same at-rest encryption key when both files
	// live in the same directory (see auth.go's resolveEncryptionKey).
	KickSessionStoreFile string

	// YouTubeClientID and YouTubeClientSecret identify this app to
	// Google's OAuth server. Create credentials at
	// https://console.cloud.google.com/apis/credentials with the
	// YouTube Data API v3 enabled.
	YouTubeClientID     string
	YouTubeClientSecret string
	// YouTubeRedirectURL is the OAuth callback URL registered for the
	// app above; it must exactly match one of its authorized redirect
	// URIs.
	YouTubeRedirectURL string
	// YouTubeSessionStoreFile is where authenticated YouTube sessions
	// are persisted, encrypted — the YouTube equivalent of
	// SessionStoreFile.
	YouTubeSessionStoreFile string

	// ChatHistoryFile is where recent chat is written on shutdown and
	// read back on startup, so a deploy doesn't blank the chat windows
	// (see chat_snapshot.go). Not persisted if left empty.
	ChatHistoryFile string
	// AutoBanFile is where each moderator's auto-ban lists, and the
	// record of which messages they've banned people for, are kept (see
	// autoban.go). Kept in memory only if left empty.
	AutoBanFile string

	// ChatRecordDir, ChatRecordDays and ChatRecordMaxBytes control the
	// long-running record of Kick chat and moderation (see
	// chat_record.go). Recording is off unless ChatRecordDays is
	// positive; files older than that many days are deleted, as are the
	// oldest ones whenever the record outgrows ChatRecordMaxBytes
	// (no size limit if zero).
	ChatRecordDir      string
	ChatRecordDays     int
	ChatRecordMaxBytes int64
}

// Server bundles the HTTP server and its dependencies.
type Server struct {
	cfg  Config
	mux  *http.ServeMux
	auth *authStore

	// channelIDs caches the login -> broadcaster ID lookups needed by
	// the moderation endpoints, which take numeric IDs rather than
	// channel names.
	channelIDsMu sync.Mutex
	channelIDs   map[string]string

	// twitchBadges caches each broadcaster's badge catalog (see
	// twitch_badges.go), so a badge on an incoming chat message can be
	// resolved to Twitch's own image for it without refetching on every
	// chat connection.
	twitchBadgesMu sync.Mutex
	twitchBadges   map[string]twitchBadgeCatalog

	kickAuth      *kickAuthStore
	kickHub       *kickHub
	kickPublicKey *kickPublicKeyCache
	// kickAppToken caches the app-level access token used for webhook
	// subscription management (see kickAppTokenCache in
	// kick_webhooks.go) — never a signed-in viewer's own token, which
	// Kick would silently attribute subscriptions to instead of the
	// broadcaster actually being watched.
	kickAppToken *kickAppTokenCache

	// kickChannelIDs caches the slug -> broadcaster_user_id lookups
	// needed by Kick's moderation and event-subscription endpoints.
	kickChannelIDsMu sync.Mutex
	kickChannelIDs   map[string]int64

	// twitchChatHistory and kickChatHistory hold the last few chat
	// messages seen per channel, so a newly connected viewer gets some
	// context instead of a blank chat log. See chat_history.go.
	twitchChatHistory *chatHistoryCache[string, chatMessageDTO]
	kickChatHistory   *chatHistoryCache[int64, kickChatMessageDTO]
	// kickBanHistory holds recent ban/timeout notices per broadcaster,
	// replayed alongside kickChatHistory; kickRecentBans stops a ban made
	// from this app from showing twice when Kick's own moderation.banned
	// webhook for it arrives too, and catches messages delivered after
	// their sender's ban. See kick_bans.go.
	kickBanHistory *chatHistoryCache[int64, kickBannedDTO]
	kickRecentBans *kickRecentBans
	// twitchNoticeHistory and kickNoticeHistory hold each channel's
	// recent subs, gifts, raids and so on — what the UI's notifications
	// window shows — replayed like chat history. YouTube's are already
	// part of its hub's backlog. See notice_history.go.
	twitchNoticeHistory *chatHistoryCache[string, savedNotice]
	kickNoticeHistory   *chatHistoryCache[int64, kickSavedNotice]
	// kickWebhookIDs remembers recent webhook delivery IDs, so a
	// redelivery can be logged as one (see handleKickWebhook).
	kickWebhookIDs *recentIDs
	// kickSubscriptionLocks holds a *sync.Mutex per broadcaster ID; see
	// lockKickSubscriptions.
	kickSubscriptionLocks sync.Map

	youtubeAuth *youtubeAuthStore
	// youtubeBanIDs maps bans made from this app to YouTube's ban IDs,
	// so they can be undone (see youtube_moderation.go).
	youtubeBanIDs *youtubeBanIDs

	// userInfo caches account lookups for the user card (user_info.go).
	userInfo *userInfoCache

	// instanceID identifies this particular running process — a fresh
	// random value minted on every startup, exposed via /api/health so
	// the frontend can detect a redeploy (the old process replaced by a
	// new one) and reload to pick up the new build, rather than just
	// resuming its chat streams against the new process on the same
	// stale JS bundle.
	instanceID string

	// youtubeChatConn is a shared gRPC connection to YouTube's live chat
	// streaming service, dialed lazily on first use by
	// youtubeChatServiceClient (see youtube_stream.go).
	youtubeChatConnOnce sync.Once
	youtubeChatConn     *grpc.ClientConn
	youtubeChatConnErr  error

	// youtubeHubs holds the one running youtubeChatHub per live chat ID,
	// shared by every tab watching that chat (see youtube_chat_hub.go).
	youtubeHubsMu sync.Mutex
	youtubeHubs   map[string]*youtubeChatHub
	// youtubeResume holds, per live chat ID, the backlog and stream
	// position the previous process saved (see chat_snapshot.go), handed
	// to that chat's hub the first time a tab reopens it.
	youtubeResume map[string]youtubeChatHubResume

	// stopping is closed when the server starts shutting down. The chat
	// streams are open-ended responses, so each one watches it and ends;
	// otherwise Shutdown would wait out its whole deadline on every
	// deploy for connections that were never going to finish.
	stopping chan struct{}

	// autoBan holds each moderator's auto-ban lists (see autoban.go).
	autoBan *autoBanStore

	// chatRecord is the opt-in record of Kick chat and moderation; nil
	// when recording is off (see chat_record.go).
	chatRecord *chatRecorder
}

// New builds a Server ready to serve.
func New(cfg Config) *Server {
	instanceID, err := randomToken()
	if err != nil {
		// crypto/rand failing is essentially unheard of, but a
		// timestamp is a perfectly fine fallback for what's ultimately
		// just a per-process cache-buster, not a security token.
		instanceID = strconv.FormatInt(time.Now().UnixNano(), 36)
	}

	s := &Server{
		cfg:          cfg,
		mux:          http.NewServeMux(),
		auth:         newAuthStore(cfg.SessionStoreFile, cfg.SessionEncryptionKey),
		channelIDs:   make(map[string]string),
		twitchBadges: make(map[string]twitchBadgeCatalog),
		instanceID:   instanceID,
		stopping:     make(chan struct{}),

		kickAuth:       newKickAuthStore(cfg.KickSessionStoreFile, cfg.SessionEncryptionKey),
		kickHub:        newKickHub(),
		kickPublicKey:  &kickPublicKeyCache{},
		kickAppToken:   &kickAppTokenCache{},
		kickChannelIDs: make(map[string]int64),

		twitchChatHistory: newChatHistoryCache[string, chatMessageDTO](chatHistoryLimit, func(m chatMessageDTO) string { return m.ID }),
		kickChatHistory:   newChatHistoryCache[int64, kickChatMessageDTO](chatHistoryLimit, func(m kickChatMessageDTO) string { return m.ID }),
		kickBanHistory:    newChatHistoryCache[int64, kickBannedDTO](chatHistoryLimit, func(b kickBannedDTO) string { return b.ID }),
		kickRecentBans:    newKickRecentBans(),
		kickWebhookIDs:    newRecentIDs(kickWebhookIDsRemembered),

		twitchNoticeHistory: newChatHistoryCache[string, savedNotice](noticeHistoryLimit, func(n savedNotice) string { return n.ID }),
		kickNoticeHistory:   newChatHistoryCache[int64, kickSavedNotice](noticeHistoryLimit, func(n kickSavedNotice) string { return n.Meta.EventID }),

		youtubeAuth:   newYouTubeAuthStore(cfg.YouTubeSessionStoreFile, cfg.SessionEncryptionKey),
		youtubeBanIDs: newYouTubeBanIDs(),
		userInfo:      newUserInfoCache(),
		autoBan:       newAutoBanStore(cfg.AutoBanFile),
		chatRecord:    newChatRecorder(cfg.ChatRecordDir, cfg.ChatRecordDays, cfg.ChatRecordMaxBytes),
	}
	s.loadChatSnapshot()
	s.routes()

	// Best-effort and non-blocking: this shouldn't delay startup or stop
	// the server from coming up if Kick is slow/unreachable. clearKickWebhookSubscriptionsBestEffort
	// runs the same cleanup again on a clean shutdown (see ListenAndServe)
	// so subscriptions don't linger either way.
	go s.clearKickWebhookSubscriptionsBestEffort("startup")

	return s
}

// clearKickWebhookSubscriptionsBestEffort clears every Kick webhook
// subscription this app currently has, logging (rather than
// propagating) any failure — Kick being slow, unreachable, or rejecting
// the request is never worth blocking startup or shutdown over. No-op
// if Kick isn't configured. when is folded into the log line on
// failure ("startup" or "shutdown") so it's clear which call failed.
func (s *Server) clearKickWebhookSubscriptionsBestEffort(when string) {
	if s.cfg.KickClientID == "" || s.cfg.KickClientSecret == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := clearKickWebhookSubscriptions(ctx, s.cfg); err != nil {
		log.Printf("kick: could not clear webhook subscriptions on %s: %v", when, err)
	}
}

// ListenAndServe starts the HTTP server and blocks until it's told to
// stop — via SIGINT/SIGTERM, or the listener failing outright — clearing
// out this app's Kick webhook subscriptions on the way out either way
// they were left registered by clearKickWebhookSubscriptionsBestEffort's
// startup call, this is what removes them again on a normal shutdown,
// rather than leaving them sitting on Kick's side until the process
// happens to start back up.
func (s *Server) ListenAndServe() error {
	httpServer := &http.Server{
		Addr:    ":" + s.cfg.Port,
		Handler: s.withCORS(s.mux),
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		// The listener itself failed (e.g. the port's already in use) —
		// nothing was ever serving, so there's nothing to clean up.
		return err
	case <-ctx.Done():
	}

	// Saved first, so it's on disk even if the rest of shutdown outlasts
	// the grace period and the process is killed — then again at the
	// end, to pick up anything that arrived while connections drained.
	s.saveChatSnapshot()
	defer s.saveChatSnapshot()
	defer s.chatRecord.close()

	s.clearKickWebhookSubscriptionsBestEffort("shutdown")

	close(s.stopping)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return httpServer.Shutdown(shutdownCtx)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)

	s.mux.HandleFunc("GET /api/auth/twitch/login", s.handleTwitchLogin)
	s.mux.HandleFunc("GET /api/auth/twitch/callback", s.handleTwitchCallback)
	s.mux.HandleFunc("GET /api/auth/session", s.handleAuthSession)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleAuthLogout)

	s.mux.HandleFunc("GET /api/twitch/moderated-channels", s.handleModeratedChannels)
	s.mux.HandleFunc("GET /api/twitch/users/{id}", s.handleGetTwitchUser)
	s.mux.HandleFunc("GET /api/chat/stream", s.handleChatStream)

	s.mux.HandleFunc("GET /api/twitch/channel-info", s.handleGetTwitchChannelInfo)
	s.mux.HandleFunc("PATCH /api/twitch/channel-info", s.handleUpdateTwitchChannelInfo)
	s.mux.HandleFunc("GET /api/twitch/categories", s.handleSearchTwitchCategories)

	s.mux.HandleFunc("POST /api/chat/messages", s.handleSendChatMessage)
	s.mux.HandleFunc("DELETE /api/chat/messages", s.handleDeleteChatMessage)
	s.mux.HandleFunc("GET /api/chat/emotes", s.handleGetTwitchEmotes)
	s.mux.HandleFunc("POST /api/chat/bans", s.handleBanUser)
	s.mux.HandleFunc("POST /api/chat/timeouts", s.handleTimeoutUser)
	s.mux.HandleFunc("DELETE /api/chat/bans", s.handleUnbanUser)
	s.mux.HandleFunc("POST /api/chat/automod", s.handleResolveAutomodMessage)

	s.mux.HandleFunc("GET /api/auth/kick/login", s.handleKickLogin)
	s.mux.HandleFunc("GET /api/auth/kick/callback", s.handleKickCallback)
	s.mux.HandleFunc("GET /api/auth/kick/session", s.handleKickAuthSession)
	s.mux.HandleFunc("POST /api/auth/kick/logout", s.handleKickAuthLogout)

	s.mux.HandleFunc("GET /api/kick/channel", s.handleKickOwnChannel)
	s.mux.HandleFunc("GET /api/kick/channel-info", s.handleGetKickChannelInfo)
	s.mux.HandleFunc("PATCH /api/kick/channel-info", s.handleUpdateKickChannelInfo)
	s.mux.HandleFunc("GET /api/kick/categories", s.handleSearchKickCategories)
	s.mux.HandleFunc("GET /api/kick/chat/stream", s.handleKickChatStream)
	s.mux.HandleFunc("POST /api/kick/chat/messages", s.handleSendKickChatMessage)
	s.mux.HandleFunc("DELETE /api/kick/chat/messages", s.handleDeleteKickChatMessage)
	s.mux.HandleFunc("GET /api/kick/chat/emotes", s.handleGetKickEmotes)
	s.mux.HandleFunc("POST /api/kick/bans", s.handleBanKickUser)
	s.mux.HandleFunc("POST /api/kick/timeouts", s.handleTimeoutKickUser)
	s.mux.HandleFunc("DELETE /api/kick/bans", s.handleUnbanKickUser)
	s.mux.HandleFunc("POST /api/kick/bot-flags", s.handleKickBotFlag)
	// Called by Kick's servers, not the browser — no session cookie, no
	// CORS involved; authenticated instead via RSA signature (see
	// kick_webhooks.go).
	s.mux.HandleFunc("POST /api/kick/webhook", s.handleKickWebhook)

	s.mux.HandleFunc("GET /api/auth/youtube/login", s.handleYouTubeLogin)
	s.mux.HandleFunc("GET /api/auth/youtube/callback", s.handleYouTubeCallback)
	s.mux.HandleFunc("GET /api/auth/youtube/session", s.handleYouTubeAuthSession)
	s.mux.HandleFunc("POST /api/auth/youtube/logout", s.handleYouTubeAuthLogout)

	s.mux.HandleFunc("GET /api/youtube/live-chat/own", s.handleOwnYouTubeLiveChat)
	s.mux.HandleFunc("GET /api/youtube/live-chat/resolve", s.handleResolveYouTubeVideo)
	s.mux.HandleFunc("GET /api/youtube/chat/stream", s.handleYouTubeChatStream)
	s.mux.HandleFunc("POST /api/youtube/chat/messages", s.handleSendYouTubeChatMessage)
	s.mux.HandleFunc("DELETE /api/youtube/chat/messages", s.handleDeleteYouTubeChatMessage)
	s.mux.HandleFunc("POST /api/youtube/bans", s.handleBanYouTubeUser)
	s.mux.HandleFunc("POST /api/youtube/timeouts", s.handleTimeoutYouTubeUser)
	s.mux.HandleFunc("DELETE /api/youtube/bans", s.handleUnbanYouTubeUser)
	s.mux.HandleFunc("GET /api/youtube/users/{id}", s.handleGetYouTubeUser)

	s.mux.HandleFunc("GET /api/autoban/{platform}", s.handleGetAutoBanList)
	s.mux.HandleFunc("POST /api/autoban/{platform}/bans", s.handleRecordBanMessage)
	s.mux.HandleFunc("POST /api/autoban/{platform}/entries", s.handleAddAutoBanEntry)
	s.mux.HandleFunc("DELETE /api/autoban/{platform}/entries", s.handleRemoveAutoBanEntry)
	s.mux.HandleFunc("POST /api/autoban/{platform}/dismissals", s.handleDismissAutoBanSuggestion)

	if info, err := os.Stat(s.cfg.UIDistDir); err == nil && info.IsDir() {
		s.mux.Handle("/", http.FileServer(http.Dir(s.cfg.UIDistDir)))
	}
}

// withCORS grants cross-origin access to s.cfg.AllowedOrigin only, if
// configured. No CORS headers are sent at all otherwise (the safe
// default): the documented dev setup (Vite's proxy) and the production
// setup (this server serving the built UI) both reach the API
// same-origin, where CORS doesn't even apply, so a session cookie — the
// one credential a cross-origin request could try to ride along — is
// never exposed to a third-party origin by default. A wildcard origin is
// deliberately not offered: combined with a credentialed request it
// would let any site read authenticated responses.
func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.AllowedOrigin != "" {
			w.Header().Set("Access-Control-Allow-Origin", s.cfg.AllowedOrigin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			w.Header().Set("Vary", "Origin")
		}

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}
