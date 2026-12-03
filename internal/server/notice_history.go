package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// noticeHistoryLimit caps how many support/raid notices are kept per
// channel for replay — the same number the UI's notifications window
// holds.
const noticeHistoryLimit = 200

// noticeMeta is embedded in every DTO that feeds the UI's notifications
// window (subs, gift subs, raids, cheers, watch streaks, Kicks). The ID
// lets the browser recognize a notice it's already showing when history
// is replayed on reconnect, and the time keeps a replayed notice at the
// moment it happened rather than the moment it was replayed.
type noticeMeta struct {
	EventID   string `json:"eventId,omitempty"`
	EventTime int64  `json:"eventTime,omitempty"`
}

func (m *noticeMeta) setNotice(id string, at int64) {
	m.EventID = id
	m.EventTime = at
}

// noticeDTO is any DTO embedding noticeMeta, by pointer.
type noticeDTO interface {
	setNotice(id string, at int64)
}

// savedNotice is one Twitch notice exactly as it was sent to the
// browser, kept so it can be replayed to a tab that connects later —
// including after a restart (see chat_snapshot.go).
type savedNotice struct {
	ID    string          `json:"id"`
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

func (n savedNotice) writeTo(w http.ResponseWriter) {
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", n.Event, n.Data)
}

// kickSavedNotice is one Kick notice, kept as the webhook payload it
// came from rather than as rendered SSE: the DTO names the channel as
// the viewer typed it, which isn't known until replay.
type kickSavedNotice struct {
	Meta        noticeMeta                  `json:"meta"`
	GiftSubs    *kickSubscriptionGiftsEvent `json:"giftSubs,omitempty"`
	KicksGifted *kickKicksGiftedEvent       `json:"kicksGifted,omitempty"`
}

func (n kickSavedNotice) streamEvent() kickStreamEvent {
	if n.GiftSubs != nil {
		return kickStreamEvent{kind: "giftsub", giftSubs: *n.GiftSubs, notice: n.Meta}
	}
	if n.KicksGifted != nil {
		return kickStreamEvent{kind: "kicksgifted", kicksGifted: *n.KicksGifted, notice: n.Meta}
	}
	return kickStreamEvent{}
}

// writeNotice stamps dto with id and the current time, relays it as an
// SSE event, and hands the result to record (if set) to keep for
// replay.
func writeNotice(w http.ResponseWriter, record func(savedNotice), event, id string, dto noticeDTO) {
	dto.setNotice(id, time.Now().UnixMilli())
	data, err := json.Marshal(dto)
	if err != nil {
		return
	}
	notice := savedNotice{ID: id, Event: event, Data: data}
	notice.writeTo(w)
	if record != nil {
		record(notice)
	}
}

// noticeFallbackID derives an ID for a notice whose source gives it
// none, from its content. Twitch delivers the same event once to every
// moderator watching, so the ID has to come out the same for each of
// them; the 30-second bucket keeps two genuinely separate but identical
// events (the same cheer sent twice) from collapsing into one.
func noticeFallbackID(kind string, parts ...string) string {
	bucket := time.Now().Unix() / 30
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%d", kind, strings.Join(parts, "\x00"), bucket)))
	return kind + "-" + hex.EncodeToString(sum[:8])
}
