package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/danotchuuy/multi-stream-moderation/internal/twitch"
)

// Two moderators watching the same channel each get Twitch's copy of
// an event; both copies must come out as the same notice so it's kept
// (and shown) once.
func TestRelayTwitchNotificationRecordsNoticeOnce(t *testing.T) {
	history := newChatHistoryCache[string, savedNotice](noticeHistoryLimit, func(n savedNotice) string { return n.ID })
	record := func(n savedNotice) { history.add("123", n) }

	resub := twitch.Notification{Type: "channel.chat.notification", Event: json.RawMessage(`{
		"message_id": "abc-123",
		"notice_type": "resub",
		"chatter_user_name": "Fan",
		"message": {"text": "hi"},
		"resub": {"cumulative_months": 3, "sub_tier": "1000"}
	}`)}
	cheer := twitch.Notification{Type: "channel.cheer", Event: json.RawMessage(`{"user_name": "Fan", "bits": 100}`)}

	for range 2 {
		relayTwitchNotification(httptest.NewRecorder(), "achannel", resub, nil, record)
		relayTwitchNotification(httptest.NewRecorder(), "achannel", cheer, nil, record)
	}

	saved := history.recent("123")
	if len(saved) != 2 || saved[0].Event != "sub" || saved[1].Event != "cheer" {
		t.Fatalf("saved = %+v, want one sub then one cheer", saved)
	}
	if saved[0].ID != "abc-123" {
		t.Errorf("sub notice ID = %q, want Twitch's message_id", saved[0].ID)
	}

	// What's replayed is what the browser needs to recognize it again.
	rec := httptest.NewRecorder()
	saved[0].writeTo(rec)
	events := sseEvents(t, rec.Body.String())
	if len(events) != 1 || events[0].event != "sub" {
		t.Fatalf("replayed events = %+v, want one \"sub\" event", events)
	}
	var dto subDTO
	if err := json.Unmarshal([]byte(events[0].data), &dto); err != nil {
		t.Fatal(err)
	}
	if dto.EventID != "abc-123" || dto.EventTime == 0 || dto.Months != 3 || dto.Message != "hi" {
		t.Errorf("replayed dto = %+v, want the resub with its ID and time", dto)
	}
}

func TestKickSavedNoticeReplaysWithItsID(t *testing.T) {
	gift := kickSubscriptionGiftsEvent{}
	gift.Gifter.Username = "Gifter"
	gift.Giftees = make([]struct {
		UserID int64 `json:"user_id"`
	}, 3)
	saved := kickSavedNotice{Meta: noticeMeta{EventID: "kick-msg-1", EventTime: 1234}, GiftSubs: &gift}

	rec := httptest.NewRecorder()
	writeKickStreamEvent(rec, "achannel", saved.streamEvent())
	events := sseEvents(t, rec.Body.String())
	if len(events) != 1 || events[0].event != "giftsub" {
		t.Fatalf("events = %+v, want one \"giftsub\" event", events)
	}
	var dto giftSubDTO
	if err := json.Unmarshal([]byte(events[0].data), &dto); err != nil {
		t.Fatal(err)
	}
	want := giftSubDTO{noticeMeta: saved.Meta, Channel: "achannel", DisplayName: "Gifter", Count: 3}
	if dto != want {
		t.Errorf("dto = %+v, want %+v", dto, want)
	}
}
