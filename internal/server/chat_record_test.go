package server

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func readChatRecord(t *testing.T, path string) []chatRecordEntry {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open record: %v", err)
	}
	defer f.Close()
	var out []chatRecordEntry
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e chatRecordEntry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("bad line %q: %v", sc.Text(), err)
		}
		out = append(out, e)
	}
	return out
}

func TestChatRecorderOffByDefault(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "record")
	if r := newChatRecorder(dir, 0, 0); r != nil {
		t.Fatalf("recorder with 0 days should be nil")
	}
	if r := newChatRecorder("", 30, 0); r != nil {
		t.Fatalf("recorder with no directory should be nil")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("directory was created while recording is off")
	}
	// A nil recorder must be safe to use.
	var r *chatRecorder
	r.add(chatRecordEntry{Type: chatRecordMessage})
	r.close()
}

func TestChatRecorderWritesOneFilePerDay(t *testing.T) {
	dir := t.TempDir()
	r := newChatRecorder(dir, 30, 0)
	now := time.Date(2026, 12, 3, 23, 59, 0, 0, time.UTC)
	r.now = func() time.Time { return now }

	r.add(chatRecordEntry{Type: chatRecordMessage, Channel: 7, UserID: 1, Username: "a", Text: "hello\nworld"})
	r.add(chatRecordEntry{Type: chatRecordBan, Channel: 7, UserID: 1, Moderator: "mod"})
	now = now.Add(2 * time.Minute)
	r.add(chatRecordEntry{Type: chatRecordMessage, Channel: 7, UserID: 2, Text: "next day", At: 42})
	r.close()

	first := readChatRecord(t, filepath.Join(dir, "kick-2026-12-03.jsonl"))
	if len(first) != 2 || first[0].Text != "hello\nworld" || first[1].Type != chatRecordBan {
		t.Fatalf("first day = %+v", first)
	}
	if first[0].At != time.Date(2026, 12, 3, 23, 59, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("missing time was not filled in: %d", first[0].At)
	}
	second := readChatRecord(t, filepath.Join(dir, "kick-2026-12-04.jsonl"))
	if len(second) != 1 || second[0].At != 42 {
		t.Fatalf("second day = %+v", second)
	}
	info, err := os.Stat(filepath.Join(dir, "kick-2026-12-03.jsonl"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("record file mode = %v, %v", info.Mode().Perm(), err)
	}
}

func TestChatRecorderPrunesByAgeAndSize(t *testing.T) {
	dir := t.TempDir()
	write := func(day string, size int) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "kick-"+day+".jsonl"), []byte(strings.Repeat("x", size)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	write("2026-11-01", 10) // far older than 7 days
	write("2026-11-25", 10) // ended more than 7 days ago
	write("2026-11-26", 10) // ended less than 7 days ago: kept by age
	write("2026-12-01", 400)
	write("2026-12-02", 400)
	write("2026-12-03", 400)
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	r := &chatRecorder{dir: dir, retention: 7 * 24 * time.Hour, maxBytes: 900}
	r.now = func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }
	r.pruneLocked()

	for name, want := range map[string]bool{
		"kick-2026-11-01.jsonl": false,
		"kick-2026-11-25.jsonl": false,
		// Within the retention period, but dropped as the oldest when
		// the record was over its size limit.
		"kick-2026-11-26.jsonl": false,
		"kick-2026-12-01.jsonl": false,
		"kick-2026-12-02.jsonl": true,
		"kick-2026-12-03.jsonl": true,
		"notes.txt":             true,
	} {
		if exists(name) != want {
			t.Errorf("%s: exists = %v, want %v", name, exists(name), want)
		}
	}

	// Today's file survives even when it alone is over the limit.
	r.maxBytes = 100
	r.pruneLocked()
	if exists("kick-2026-12-02.jsonl") || !exists("kick-2026-12-03.jsonl") {
		t.Errorf("size pruning should keep only today's file")
	}

	// With no size limit, only age matters.
	write("2026-11-27", 5000)
	r.maxBytes = 0
	r.pruneLocked()
	if !exists("kick-2026-11-27.jsonl") {
		t.Errorf("file inside the retention period was pruned with no size limit")
	}
}

func TestRecordKickChatMessage(t *testing.T) {
	dir := t.TempDir()
	s := &Server{chatRecord: newChatRecorder(dir, 30, 0)}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	s.chatRecord.now = func() time.Time { return now }

	var msg kickChatMessageEvent
	msg.MessageID = "m1"
	msg.Broadcaster.UserID = 7
	msg.Sender.UserID = 99
	msg.Sender.Username = "chatter"
	msg.Sender.Identity = &kickIdentity{Badges: []kickBadge{{Type: "subscriber", Count: 3}, {Type: "og"}}}
	msg.Content = "hi [emote:1:KEKW]"
	msg.CreatedAt = "2026-12-03T11:59:58Z"
	msg.RepliesTo = &kickReplyRef{MessageID: "m0"}
	s.recordKickChatMessage(msg)
	s.chatRecord.close()

	got := readChatRecord(t, filepath.Join(dir, "kick-2026-12-03.jsonl"))
	if len(got) != 1 {
		t.Fatalf("got %d entries", len(got))
	}
	e := got[0]
	if e.Type != chatRecordMessage || e.Channel != 7 || e.MessageID != "m1" || e.UserID != 99 ||
		e.Username != "chatter" || e.Text != "hi [emote:1:KEKW]" || !e.Reply ||
		len(e.Badges) != 2 || e.Badges[0] != "subscriber" || e.Badges[1] != "og" {
		t.Fatalf("entry = %+v", e)
	}
	if e.At != time.Date(2026, 12, 3, 11, 59, 58, 0, time.UTC).UnixMilli() {
		t.Fatalf("At = %d, want the message's own time", e.At)
	}

	// Recording off: must not panic.
	(&Server{}).recordKickChatMessage(msg)
}

func TestKickBanIsRecordedOnce(t *testing.T) {
	dir := t.TempDir()
	s := newKickBanTestServer()
	s.chatRecord = newChatRecorder(dir, 30, 0)
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	s.chatRecord.now = func() time.Time { return now }

	expires := "2026-12-03T12:10:00Z"
	timeout := kickWebhookBan(7, 99, "chatter", "mod", "2026-12-03T12:00:00Z", &expires)
	s.recordKickBan(7, timeout)
	// The same timeout reported again (the app's own action, then
	// Kick's webhook for it) is one event, not two.
	s.recordKickBan(7, timeout)
	s.recordKickBan(7, kickWebhookBan(7, 100, "other", "mod", "2026-12-03T12:00:01Z", nil))
	s.chatRecord.close()

	got := readChatRecord(t, filepath.Join(dir, "kick-2026-12-03.jsonl"))
	if len(got) != 2 {
		t.Fatalf("got %d entries, want 2: %+v", len(got), got)
	}
	if e := got[0]; e.Type != chatRecordBan || e.Channel != 7 || e.UserID != 99 || e.Username != "chatter" ||
		e.Moderator != "mod" || e.Reason != "spam" || e.DurationMinutes != 10 {
		t.Fatalf("timeout entry = %+v", e)
	}
	if e := got[1]; e.UserID != 100 || e.DurationMinutes != 0 {
		t.Fatalf("permanent ban entry = %+v", e)
	}
}

func TestKickBanFromMessageIsRecorded(t *testing.T) {
	dir := t.TempDir()
	r := newChatRecorder(dir, 30, 0)
	r.now = func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }
	r.add(chatRecordEntry{
		Type: chatRecordBanMessage, Channel: 7, MessageID: "m1", UserID: 99,
		Username: "chatter", Text: "buy followers", Moderator: "mod",
	})
	r.close()

	got := readChatRecord(t, filepath.Join(dir, "kick-2026-12-03.jsonl"))
	if len(got) != 1 || got[0].Type != "banmessage" || got[0].MessageID != "m1" || got[0].Text != "buy followers" {
		t.Fatalf("got %+v", got)
	}
}
