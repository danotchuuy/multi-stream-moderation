package server

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"
)

// chatSnapshot is every chat backlog this process holds, written to
// disk on shutdown and read back on startup so a deploy doesn't blank
// the chat windows: without it the replacement process starts with
// nothing to replay, and every tab reloads into an empty log (see
// useAutoReloadOnDeploy in the UI).
//
// It's plain JSON rather than encrypted like the session stores: it
// only holds chat that was already shown to everyone in the channel.
type chatSnapshot struct {
	Twitch   map[string][]chatMessageDTO     `json:"twitch,omitempty"`
	Kick     map[int64][]kickChatMessageDTO  `json:"kick,omitempty"`
	KickBans map[int64][]kickBannedDTO       `json:"kickBans,omitempty"`
	YouTube  map[string]youtubeChatHubResume `json:"youtube,omitempty"`
	// The notices behind the UI's notifications window. YouTube's are
	// events in its hub backlog, so they're already covered above.
	TwitchNotices map[string][]savedNotice    `json:"twitchNotices,omitempty"`
	KickNotices   map[int64][]kickSavedNotice `json:"kickNotices,omitempty"`
}

// youtubeChatHubResume is what a youtubeChatHub needs to pick up where
// the previous process's hub for the same live chat left off.
type youtubeChatHubResume struct {
	// PageToken resumes YouTube's stream right after the last message
	// in Backlog, so nothing is missed or sent twice across the restart.
	PageToken string             `json:"pageToken,omitempty"`
	Backlog   []youtubeChatEvent `json:"backlog,omitempty"`
	// SavedAt (Unix seconds) is when the hub was last running, so a chat
	// nobody ever reopens is eventually dropped — see
	// youtubeResumeMaxAge.
	SavedAt int64 `json:"savedAt"`
}

// youtubeResumeMaxAge is how long a saved YouTube chat is kept waiting
// for someone to reopen it. A live chat ID belongs to one broadcast, so
// past this it's a finished stream rather than one mid-deploy.
const youtubeResumeMaxAge = 24 * time.Hour

// writeFileAtomic replaces path with data via a temp file and rename,
// so a crash mid-write can't leave a truncated file behind.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// saveChatSnapshot writes the current chat backlogs to
// Config.ChatHistoryFile. Failure is logged, never fatal: the cost is
// only a blank chat window after the restart.
func (s *Server) saveChatSnapshot() {
	if s.cfg.ChatHistoryFile == "" {
		return
	}
	snap := chatSnapshot{
		Twitch:   s.twitchChatHistory.snapshot(),
		Kick:     s.kickChatHistory.snapshot(),
		KickBans: s.kickBanHistory.snapshot(),
		YouTube:  make(map[string]youtubeChatHubResume),

		TwitchNotices: s.twitchNoticeHistory.snapshot(),
		KickNotices:   s.kickNoticeHistory.snapshot(),
	}

	s.youtubeHubsMu.Lock()
	// Chats nobody has reopened since the last restart are still worth
	// carrying forward; a running hub's own state replaces them below.
	for id, resume := range s.youtubeResume {
		snap.YouTube[id] = resume
	}
	for id, h := range s.youtubeHubs {
		if resume, ok := h.resumeState(); ok {
			resume.SavedAt = time.Now().Unix()
			snap.YouTube[id] = resume
		}
	}
	s.youtubeHubsMu.Unlock()

	data, err := json.Marshal(snap)
	if err == nil {
		err = writeFileAtomic(s.cfg.ChatHistoryFile, data)
	}
	if err != nil {
		log.Printf("chat history: could not save to %s: %v", s.cfg.ChatHistoryFile, err)
	}
}

// loadChatSnapshot restores the backlogs saveChatSnapshot wrote, if
// any. Called once from New, before anything is serving.
func (s *Server) loadChatSnapshot() {
	if s.cfg.ChatHistoryFile == "" {
		return
	}
	data, err := os.ReadFile(s.cfg.ChatHistoryFile)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	var snap chatSnapshot
	if err == nil {
		err = json.Unmarshal(data, &snap)
	}
	if err != nil {
		log.Printf("chat history: could not load %s: %v", s.cfg.ChatHistoryFile, err)
		return
	}
	s.twitchChatHistory.restore(snap.Twitch)
	s.kickChatHistory.restore(snap.Kick)
	s.kickBanHistory.restore(snap.KickBans)
	s.twitchNoticeHistory.restore(snap.TwitchNotices)
	s.kickNoticeHistory.restore(snap.KickNotices)
	s.youtubeResume = make(map[string]youtubeChatHubResume)
	cutoff := time.Now().Add(-youtubeResumeMaxAge).Unix()
	for id, resume := range snap.YouTube {
		if resume.SavedAt >= cutoff {
			s.youtubeResume[id] = resume
		}
	}
}
