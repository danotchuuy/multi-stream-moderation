package server

import (
	"path/filepath"
	"testing"
)

func TestAutoBanSuggestsAfterSecondChatter(t *testing.T) {
	s := newAutoBanStore("")
	const scope = "twitch:1:somechannel"

	if count, suggest := s.recordBan(scope, "Buy followers at example.com", []string{"u1"}); count != 1 || suggest {
		t.Errorf("first ban: got (%d, %v), want (1, false)", count, suggest)
	}
	// The same chatter again is still one chatter.
	if count, suggest := s.recordBan(scope, "Buy followers at example.com", []string{"u1"}); count != 1 || suggest {
		t.Errorf("same chatter again: got (%d, %v), want (1, false)", count, suggest)
	}
	// A different message is counted on its own.
	if _, suggest := s.recordBan(scope, "something else", []string{"u2"}); suggest {
		t.Error("a different message should not be suggested")
	}
	// Case and spacing don't make it a different message.
	if count, suggest := s.recordBan(scope, "  buy FOLLOWERS  at example.com ", []string{"u2"}); count != 2 || !suggest {
		t.Errorf("second chatter: got (%d, %v), want (2, true)", count, suggest)
	}
	// Another moderator's list is unaffected.
	if count, _ := s.recordBan("twitch:2:somechannel", "Buy followers at example.com", []string{"u9"}); count != 1 {
		t.Errorf("other moderator's count = %d, want 1", count)
	}
}

func TestAutoBanStopsSuggestingOnceListedOrDismissed(t *testing.T) {
	s := newAutoBanStore("")
	const scope = "kick:1:somechannel"

	s.recordBan(scope, "spam one", []string{"u1", "u2"})
	if _, err := s.add(scope, autoBanEntry{Text: "spam one"}); err != nil {
		t.Fatal(err)
	}
	if _, suggest := s.recordBan(scope, "spam one", []string{"u3"}); suggest {
		t.Error("a message already on the list should not be suggested")
	}
	if entries, _ := s.add(scope, autoBanEntry{Text: "SPAM  one"}); len(entries) != 1 {
		t.Errorf("adding the same message twice left %d entries, want 1", len(entries))
	}

	s.recordBan(scope, "spam two", []string{"u1", "u2"})
	s.dismiss(scope, "spam two")
	if _, suggest := s.recordBan(scope, "spam two", []string{"u3"}); suggest {
		t.Error("a dismissed message should not be suggested again")
	}

	// Removing an entry shouldn't immediately re-offer it.
	if entries := s.remove(scope, "spam one", autoBanMatchExact); len(entries) != 0 {
		t.Errorf("after remove: %d entries, want 0", len(entries))
	}
	if _, suggest := s.recordBan(scope, "spam one", []string{"u4"}); suggest {
		t.Error("a removed message should not be suggested again")
	}
}

func TestAutoBanStorePersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auto-ban.json")
	const scope = "youtube:UCme:UCthem"

	s := newAutoBanStore(path)
	s.recordBan(scope, "spam", []string{"u1"})
	if _, err := s.add(scope, autoBanEntry{Text: "listed spam"}); err != nil {
		t.Fatal(err)
	}

	reloaded := newAutoBanStore(path)
	if entries := reloaded.entries(scope); len(entries) != 1 || entries[0].Text != "listed spam" {
		t.Errorf("entries after reload = %+v, want the saved entry", entries)
	}
	if count, suggest := reloaded.recordBan(scope, "spam", []string{"u2"}); count != 2 || !suggest {
		t.Errorf("after reload: got (%d, %v), want (2, true)", count, suggest)
	}
}

func TestAutoBanContainsAndFirstMessageEntries(t *testing.T) {
	s := newAutoBanStore("")
	const scope = "kick:1:somechannel"

	// The same text can be on the list both ways.
	s.add(scope, autoBanEntry{Text: "viewer counts"})
	entries, _ := s.add(scope, autoBanEntry{Text: "Viewer  Counts", Match: autoBanMatchContains})
	if len(entries) != 2 || entries[1].Match != autoBanMatchContains {
		t.Fatalf("entries = %+v, want an exact and a contains entry", entries)
	}

	// Adding an entry again updates its first-message setting in place.
	entries, _ = s.add(scope, autoBanEntry{Text: "viewer counts", FirstMessageOnly: true})
	if len(entries) != 2 || !entries[0].FirstMessageOnly || entries[1].FirstMessageOnly {
		t.Fatalf("entries = %+v, want only the exact entry marked first-message", entries)
	}

	// Removing one leaves the other.
	entries = s.remove(scope, "viewer counts", autoBanMatchContains)
	if len(entries) != 1 || entries[0].Match != autoBanMatchExact {
		t.Fatalf("after remove: %+v, want only the exact entry", entries)
	}
}
