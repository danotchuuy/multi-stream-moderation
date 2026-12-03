package main

import (
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/danotchuuy/multi-stream-moderation/internal/server"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	uiDir := os.Getenv("UI_DIST_DIR")
	if uiDir == "" {
		uiDir = "web/dist"
	}

	redirectURL := os.Getenv("TWITCH_REDIRECT_URL")
	if redirectURL == "" {
		redirectURL = "http://localhost:" + port + "/api/auth/twitch/callback"
	}

	kickRedirectURL := os.Getenv("KICK_REDIRECT_URL")
	if kickRedirectURL == "" {
		kickRedirectURL = "http://localhost:" + port + "/api/auth/kick/callback"
	}

	youtubeRedirectURL := os.Getenv("YOUTUBE_REDIRECT_URL")
	if youtubeRedirectURL == "" {
		youtubeRedirectURL = "http://localhost:" + port + "/api/auth/youtube/callback"
	}

	sessionStoreFile := os.Getenv("SESSION_STORE_FILE")
	kickSessionStoreFile := os.Getenv("KICK_SESSION_STORE_FILE")
	youtubeSessionStoreFile := os.Getenv("YOUTUBE_SESSION_STORE_FILE")
	if sessionStoreFile == "" || kickSessionStoreFile == "" || youtubeSessionStoreFile == "" {
		if configDir, err := os.UserConfigDir(); err == nil {
			// .enc, not .json: the files are AES-256-GCM encrypted, not
			// plain text — see internal/server/auth.go. All three live in
			// the same directory so they share one auto-generated
			// encryption key (session.key) rather than needing three.
			if sessionStoreFile == "" {
				sessionStoreFile = filepath.Join(configDir, "multi-stream-moderation", "sessions.enc")
			}
			if kickSessionStoreFile == "" {
				kickSessionStoreFile = filepath.Join(configDir, "multi-stream-moderation", "kick-sessions.enc")
			}
			if youtubeSessionStoreFile == "" {
				youtubeSessionStoreFile = filepath.Join(configDir, "multi-stream-moderation", "youtube-sessions.enc")
			}
		}
	}

	// Chat history and the auto-ban lists default to living beside the
	// session store, which is already the one directory this server is
	// set up to write to (a mounted volume, in a container).
	chatHistoryFile := os.Getenv("CHAT_HISTORY_FILE")
	autoBanFile := os.Getenv("AUTOBAN_FILE")
	if sessionStoreFile != "" {
		dataDir := filepath.Dir(sessionStoreFile)
		if chatHistoryFile == "" {
			chatHistoryFile = filepath.Join(dataDir, "chat-history.json")
		}
		if autoBanFile == "" {
			autoBanFile = filepath.Join(dataDir, "auto-ban.json")
		}
	}

	// Recording Kick chat for spam analysis is opt-in: nothing is kept
	// unless CHAT_RECORD_DAYS says for how long.
	chatRecordDays := envInt("CHAT_RECORD_DAYS", 0)
	chatRecordMaxMB := envInt("CHAT_RECORD_MAX_MB", 500)
	chatRecordDir := os.Getenv("CHAT_RECORD_DIR")
	if chatRecordDir == "" && sessionStoreFile != "" {
		chatRecordDir = filepath.Join(filepath.Dir(sessionStoreFile), "chat-record")
	}
	if chatRecordDays > 0 && chatRecordDir == "" {
		log.Printf("CHAT_RECORD_DAYS is set but there is nowhere to write; set CHAT_RECORD_DIR.")
	}

	cookieSecure := strings.HasPrefix(redirectURL, "https://")
	if v := os.Getenv("COOKIE_SECURE"); v != "" {
		if parsed, err := strconv.ParseBool(v); err == nil {
			cookieSecure = parsed
		} else {
			log.Printf("Invalid COOKIE_SECURE value %q, ignoring.", v)
		}
	}

	config := server.Config{
		Port:                    port,
		UIDistDir:               uiDir,
		TwitchClientID:          os.Getenv("TWITCH_CLIENT_ID"),
		TwitchClientSecret:      os.Getenv("TWITCH_CLIENT_SECRET"),
		TwitchRedirectURL:       redirectURL,
		SessionStoreFile:        sessionStoreFile,
		SessionEncryptionKey:    os.Getenv("SESSION_ENCRYPTION_KEY"),
		CookieSecure:            cookieSecure,
		AllowedOrigin:           os.Getenv("ALLOWED_ORIGIN"),
		KickClientID:            os.Getenv("KICK_CLIENT_ID"),
		KickClientSecret:        os.Getenv("KICK_CLIENT_SECRET"),
		KickRedirectURL:         kickRedirectURL,
		KickSessionStoreFile:    kickSessionStoreFile,
		YouTubeClientID:         os.Getenv("YOUTUBE_CLIENT_ID"),
		YouTubeClientSecret:     os.Getenv("YOUTUBE_CLIENT_SECRET"),
		YouTubeRedirectURL:      youtubeRedirectURL,
		YouTubeSessionStoreFile: youtubeSessionStoreFile,
		ChatHistoryFile:         chatHistoryFile,
		AutoBanFile:             autoBanFile,
		ChatRecordDir:           chatRecordDir,
		ChatRecordDays:          chatRecordDays,
		ChatRecordMaxBytes:      int64(chatRecordMaxMB) << 20,
	}
	if config.TwitchClientID == "" {
		log.Printf("Missing twitch client id.")
	}
	if config.TwitchClientSecret == "" {
		log.Printf("Missing twitch client secret.")
	}
	if config.KickClientID == "" {
		log.Printf("Missing kick client id.")
	}
	if config.KickClientSecret == "" {
		log.Printf("Missing kick client secret.")
	}
	if config.YouTubeClientID == "" {
		log.Printf("Missing youtube client id.")
	}
	if config.YouTubeClientSecret == "" {
		log.Printf("Missing youtube client secret.")
	}
	srv := server.New(config)
	log.Printf("listening on :%s", port)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}

// envInt reads a non-negative whole number from the environment,
// falling back to def (with a log line) if it's unset or malformed.
func envInt(name string, def int) int {
	v := os.Getenv(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		log.Printf("Invalid %s value %q, ignoring.", name, v)
		return def
	}
	return n
}
