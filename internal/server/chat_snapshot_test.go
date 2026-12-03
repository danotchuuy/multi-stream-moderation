package server

import (
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestChatSnapshotSurvivesRestart(t *testing.T) {
	cfg := Config{ChatHistoryFile: filepath.Join(t.TempDir(), "chat-history.json")}

	old := New(cfg)
	old.twitchChatHistory.add("123", chatMessageDTO{ID: "t1", Text: "hello twitch"})
	old.kickChatHistory.add(456, kickChatMessageDTO{ID: "k1", Text: "hello kick"})
	old.kickBanHistory.add(456, kickBannedDTO{ID: "b1"})
	old.twitchNoticeHistory.add("123", savedNotice{ID: "n1", Event: "sub", Data: []byte(`{"displayName":"Fan"}`)})
	old.kickNoticeHistory.add(456, kickSavedNotice{
		Meta:        noticeMeta{EventID: "kn1", EventTime: 42},
		KicksGifted: &kickKicksGiftedEvent{},
	})

	f := newFakeYouTubeStream()
	h, _ := newTestYouTubeHub(f, time.Minute)
	defer h.cancel()
	sub, _, _ := h.subscribe("sess")
	h.start()
	f.waitOpened(t)
	f.send("page-2", "y1", "y2")
	recvEvent(t, sub)
	recvEvent(t, sub)
	old.youtubeHubs = map[string]*youtubeChatHub{"chat1": h}

	old.saveChatSnapshot()

	fresh := New(cfg)
	if got := fresh.twitchChatHistory.recent("123"); len(got) != 1 || got[0].Text != "hello twitch" {
		t.Errorf("twitch history = %+v, want the saved message", got)
	}
	if got := fresh.kickChatHistory.recent(456); len(got) != 1 || got[0].Text != "hello kick" {
		t.Errorf("kick history = %+v, want the saved message", got)
	}
	if got := fresh.kickBanHistory.recent(456); len(got) != 1 || got[0].ID != "b1" {
		t.Errorf("kick ban history = %+v, want the saved ban", got)
	}
	if got := fresh.twitchNoticeHistory.recent("123"); len(got) != 1 || got[0].Event != "sub" || string(got[0].Data) != `{"displayName":"Fan"}` {
		t.Errorf("twitch notices = %+v, want the saved sub", got)
	}
	if got := fresh.kickNoticeHistory.recent(456); len(got) != 1 || got[0].streamEvent().kind != "kicksgifted" || got[0].Meta.EventTime != 42 {
		t.Errorf("kick notices = %+v, want the saved Kicks gift", got)
	}

	resume, ok := fresh.youtubeResume["chat1"]
	if !ok || resume.PageToken != "page-2" || len(resume.Backlog) != 2 {
		t.Fatalf("youtube resume = %+v (found %v), want page-2 and 2 events", resume, ok)
	}

	// A hub seeded from the snapshot replays the saved messages and
	// resumes YouTube's stream from where the old one stopped.
	f2 := newFakeYouTubeStream()
	h2, _ := newTestYouTubeHub(f2, time.Minute)
	defer h2.cancel()
	h2.resume(resume)
	_, replay, _ := h2.subscribe("sess")
	if len(replay) != 2 || eventMessageID(t, replay[0]) != "y1" || eventMessageID(t, replay[1]) != "y2" {
		t.Errorf("replay = %d events, want y1 and y2", len(replay))
	}
	h2.start()
	f2.waitOpened(t)
	if got := f2.lastPageToken(); got != "page-2" {
		t.Errorf("stream opened with page token %q, want %q", got, "page-2")
	}
}

func TestChatSnapshotDropsStaleYouTubeChats(t *testing.T) {
	cfg := Config{ChatHistoryFile: filepath.Join(t.TempDir(), "chat-history.json")}

	old := New(cfg)
	backlog := []youtubeChatEvent{newYouTubeChatEvent("message", youtubeChatMessageDTO{ID: "y1"})}
	old.youtubeResume = map[string]youtubeChatHubResume{
		"recent":  {Backlog: backlog, SavedAt: time.Now().Add(-time.Hour).Unix()},
		"expired": {Backlog: backlog, SavedAt: time.Now().Add(-2 * youtubeResumeMaxAge).Unix()},
	}
	old.saveChatSnapshot()

	fresh := New(cfg)
	if _, ok := fresh.youtubeResume["recent"]; !ok {
		t.Error("a chat saved an hour ago should still be restorable")
	}
	if _, ok := fresh.youtubeResume["expired"]; ok {
		t.Error("a chat past youtubeResumeMaxAge should have been dropped")
	}
}

func (f *fakeYouTubeStream) lastPageToken() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.pageTokens) == 0 {
		return ""
	}
	return f.pageTokens[len(f.pageTokens)-1]
}

// A saved stream position YouTube no longer accepts must not be
// mistaken for the chat having ended.
func TestYouTubeChatHubDropsRejectedResumeToken(t *testing.T) {
	f := newFakeYouTubeStream()
	h, done := newTestYouTubeHub(f, time.Minute)
	defer h.cancel()
	h.resume(youtubeChatHubResume{PageToken: "stale"})
	h.subscribe("sess")
	h.start()

	f.waitOpened(t)
	f.errs <- status.Error(codes.InvalidArgument, "page token is not valid")
	f.waitOpened(t)
	if got := f.lastPageToken(); got != "" {
		t.Errorf("reopened with page token %q, want none", got)
	}
	select {
	case <-done:
		t.Fatal("hub ended instead of restarting the stream")
	default:
	}
}
