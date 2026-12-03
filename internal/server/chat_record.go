package server

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// The chat record is a long-running log of Kick chat and what
// moderators did about it, kept so spam that changes its wording every
// time — which the auto-ban list's exact matching can't catch — can be
// studied and, later, learned from: a chatter's messages followed by
// their ban are the examples of what moderators remove, and everyone
// else's messages are the examples of what they leave alone.
//
// It is off unless the operator sets a retention period (see
// Config.ChatRecordDays), and Kick-only: that is where the spam it
// exists for shows up, and Google's API terms don't allow keeping
// YouTube chat this way.
//
// One JSON object per line, one file per UTC day
// (kick-2006-01-02.jsonl), so pruning is just deleting old files.

const (
	chatRecordMessage = "message"
	chatRecordBan     = "ban"
	// chatRecordBanMessage names the message a ban made from this app
	// was for: the one whose user card the moderator banned from, or
	// that matched their auto-ban list. A sharper label than "whatever
	// the chatter said before the ban", and what makes it possible to
	// tell how early in a burst a moderator could have acted.
	chatRecordBanMessage = "banmessage"
	chatRecordUnban      = "unban"
	chatRecordDelete     = "delete"

	// chatRecordBotFlag and chatRecordNotBot are the trial of flagging
	// possible bots from their first message (see botSuspicion.ts in
	// the UI): a dashboard flagged the chatter, and a moderator said
	// the flag was wrong. Set against the bans that follow, these are
	// how the flag's hit and false-alarm rates get measured.
	chatRecordBotFlag = "botflag"
	chatRecordNotBot  = "notbot"

	chatRecordFilePrefix = "kick-"
	chatRecordFileSuffix = ".jsonl"
	chatRecordDayLayout  = "2006-01-02"
)

// chatRecordEntry is one line of the record. Which fields are set
// depends on Type; all are optional in the JSON so lines stay short.
type chatRecordEntry struct {
	Type string `json:"type"`
	// At is when it happened, Unix milliseconds.
	At int64 `json:"at"`
	// Channel is the broadcaster's Kick user ID. Not known for a
	// delete, which Kick addresses by message ID alone.
	Channel   int64  `json:"channel,omitempty"`
	MessageID string `json:"messageId,omitempty"`
	// UserID and Username are the chatter: the sender of a message, or
	// the target of a ban or unban.
	UserID   int64  `json:"userId,omitempty"`
	Username string `json:"username,omitempty"`

	// Message fields.
	Text string `json:"text,omitempty"`
	// Badges are the sender's badge types (moderator, subscriber, og…):
	// a chatter with standing in the channel is unlikely to be a bot.
	Badges []string `json:"badges,omitempty"`
	Reply  bool     `json:"reply,omitempty"`

	// Ban fields. DurationMinutes is 0 for a permanent ban.
	Moderator       string `json:"moderator,omitempty"`
	Reason          string `json:"reason,omitempty"`
	DurationMinutes int    `json:"durationMinutes,omitempty"`

	// Bot-flag fields: how strongly the chatter was flagged, and why.
	Score   int      `json:"score,omitempty"`
	Reasons []string `json:"reasons,omitempty"`
}

// chatRecorder appends chatRecordEntry lines to the current day's file
// and prunes old ones. A nil *chatRecorder is valid and records
// nothing, so callers don't have to check whether recording is on.
type chatRecorder struct {
	dir       string
	retention time.Duration
	maxBytes  int64
	now       func() time.Time

	mu   sync.Mutex
	day  string
	file *os.File
	// failed is set after a write error so the log gets one line about
	// it rather than one per chat message.
	failed bool
}

// newChatRecorder returns nil (recording off) unless both dir and a
// positive retention are given. maxBytes <= 0 means no size limit.
func newChatRecorder(dir string, days int, maxBytes int64) *chatRecorder {
	if dir == "" || days <= 0 {
		return nil
	}
	r := &chatRecorder{
		dir:       dir,
		retention: time.Duration(days) * 24 * time.Hour,
		maxBytes:  maxBytes,
		now:       time.Now,
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Printf("chat record: could not create %s, recording is off: %v", dir, err)
		return nil
	}
	r.mu.Lock()
	r.pruneLocked()
	r.mu.Unlock()
	log.Printf("chat record: recording Kick chat to %s, keeping %d days", dir, days)
	return r
}

func (r *chatRecorder) add(entry chatRecordEntry) {
	if r == nil {
		return
	}
	now := r.now()
	if entry.At == 0 {
		entry.At = now.UnixMilli()
	}
	line, err := json.Marshal(entry)
	if err != nil {
		return
	}
	line = append(line, '\n')

	r.mu.Lock()
	defer r.mu.Unlock()

	// Filed under the day it was recorded rather than entry.At, so a
	// late delivery never reopens a file that pruning is about to drop.
	day := now.UTC().Format(chatRecordDayLayout)
	if r.file == nil || day != r.day {
		r.closeLocked()
		r.pruneLocked()
		f, err := os.OpenFile(r.pathFor(day), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			r.reportLocked(err)
			return
		}
		r.file, r.day = f, day
	}
	if _, err := r.file.Write(line); err != nil {
		r.reportLocked(err)
		r.closeLocked()
		return
	}
	r.failed = false
}

func (r *chatRecorder) reportLocked(err error) {
	if !r.failed {
		log.Printf("chat record: could not write to %s: %v", r.dir, err)
	}
	r.failed = true
}

func (r *chatRecorder) pathFor(day string) string {
	return filepath.Join(r.dir, chatRecordFilePrefix+day+chatRecordFileSuffix)
}

func (r *chatRecorder) closeLocked() {
	if r.file != nil {
		r.file.Close()
		r.file = nil
	}
}

// close flushes nothing (writes are unbuffered) but releases the file,
// for a clean shutdown.
func (r *chatRecorder) close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closeLocked()
}

// pruneLocked deletes day files older than the retention period, then
// — if the record is still over maxBytes — the oldest remaining ones,
// always keeping today's.
func (r *chatRecorder) pruneLocked() {
	names, err := os.ReadDir(r.dir)
	if err != nil {
		return
	}
	now := r.now().UTC()
	today := now.Format(chatRecordDayLayout)
	// A file holds a whole UTC day, so it is kept until its last
	// moment is older than the retention period.
	cutoff := now.Add(-r.retention - 24*time.Hour)

	type dayFile struct {
		day  string
		path string
		size int64
	}
	var kept []dayFile
	var total int64
	for _, e := range names {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, chatRecordFilePrefix) || !strings.HasSuffix(name, chatRecordFileSuffix) {
			continue
		}
		day := strings.TrimSuffix(strings.TrimPrefix(name, chatRecordFilePrefix), chatRecordFileSuffix)
		t, err := time.Parse(chatRecordDayLayout, day)
		if err != nil {
			continue
		}
		path := filepath.Join(r.dir, name)
		if !t.After(cutoff) {
			os.Remove(path)
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		kept = append(kept, dayFile{day, path, info.Size()})
		total += info.Size()
	}
	if r.maxBytes <= 0 {
		return
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].day < kept[j].day })
	for _, f := range kept {
		if total <= r.maxBytes || f.day == today {
			break
		}
		os.Remove(f.path)
		total -= f.size
	}
}

// recordKickChatMessage adds a chat.message.sent event to the record.
func (s *Server) recordKickChatMessage(msg kickChatMessageEvent) {
	if s.chatRecord == nil {
		return
	}
	entry := chatRecordEntry{
		Type:      chatRecordMessage,
		Channel:   msg.Broadcaster.UserID,
		MessageID: msg.MessageID,
		UserID:    msg.Sender.UserID,
		Username:  msg.Sender.Username,
		Text:      msg.Content,
		Reply:     msg.RepliesTo != nil,
	}
	if t, err := time.Parse(time.RFC3339, msg.CreatedAt); err == nil {
		entry.At = t.UnixMilli()
	}
	if msg.Sender.Identity != nil {
		for _, b := range msg.Sender.Identity.Badges {
			entry.Badges = append(entry.Badges, b.Type)
		}
	}
	s.chatRecord.add(entry)
}
