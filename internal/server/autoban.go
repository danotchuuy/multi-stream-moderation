package server

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// autoBanSuggestThreshold is how many different chatters have to be
	// banned over the same message before the app offers to add it to
	// the auto-ban list.
	autoBanSuggestThreshold = 2
	// autoBanMaxTextLength bounds a recorded message. Twitch and Kick cap
	// chat messages at 500 characters, YouTube at 200.
	autoBanMaxTextLength = 500
	autoBanMaxEntries    = 200
	// autoBanMaxRecords bounds how many distinct banned-for messages are
	// remembered per list; the least recently banned-for are dropped.
	autoBanMaxRecords = 300
	// autoBanMaxUsersPerRecord bounds the chatters remembered per
	// message — only enough to tell "more than one" reliably.
	autoBanMaxUsersPerRecord = 20
	// autoBanMinContainsLength is the shortest phrase (not counting
	// spaces) a "contains" entry may have: anything shorter turns up
	// inside ordinary words.
	autoBanMinContainsLength = 4

	// autoBanMatchExact (the default, stored as "") matches a whole
	// message; autoBanMatchContains matches the phrase anywhere in one.
	autoBanMatchExact    = ""
	autoBanMatchContains = "contains"
)

// autoBanEntry is one message on an auto-ban list: anyone who posts it
// gets banned by the dashboard of the moderator who owns the list.
type autoBanEntry struct {
	Text    string `json:"text"`
	AddedAt int64  `json:"addedAt"`
	// Match is autoBanMatchExact or autoBanMatchContains.
	Match string `json:"match,omitempty"`
	// FirstMessageOnly limits the entry to a chatter's first message in
	// the chat — for lines that are harmless from a regular but a
	// reliable tell as an opener, like a spam bot's stock greeting.
	FirstMessageOnly bool `json:"firstMessageOnly,omitempty"`
}

// autoBanRecord remembers who a moderator has banned over one message.
type autoBanRecord struct {
	Text    string   `json:"text"`
	UserIDs []string `json:"userIds"`
	LastAt  int64    `json:"lastAt"`
	// Dismissed is set once the moderator has declined to auto-ban this
	// message, so they aren't asked again every time they ban for it.
	Dismissed bool `json:"dismissed,omitempty"`
}

// autoBanList is one moderator's auto-ban state for one channel.
type autoBanList struct {
	Entries []autoBanEntry `json:"entries"`
	// Records is keyed by normalizeAutoBanText of the message.
	Records map[string]*autoBanRecord `json:"records,omitempty"`
}

// autoBanStore holds every auto-ban list, keyed by platform, signed-in
// account and channel (see autoBanScope). A list belongs to the
// moderator who built it rather than to the channel: this server can't
// verify who moderates a Kick or YouTube channel, so a shared list
// would let anyone who signs in decide who another moderator's
// dashboard bans.
//
// The server only stores the lists. Matching chat against them and
// issuing the bans happens in the moderator's own dashboard (see
// useAutoBan in the UI), through the same ban endpoints as a manual
// ban.
type autoBanStore struct {
	path string

	mu    sync.Mutex
	lists map[string]*autoBanList
}

func newAutoBanStore(path string) *autoBanStore {
	s := &autoBanStore{path: path, lists: make(map[string]*autoBanList)}
	if path == "" {
		return s
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s
	}
	if err == nil {
		err = json.Unmarshal(data, &s.lists)
	}
	if err != nil {
		log.Printf("auto-ban: could not load %s, starting with empty lists: %v", path, err)
		s.lists = make(map[string]*autoBanList)
	}
	return s
}

// normalizeAutoBanText folds case and whitespace, so the same message
// is recognized however it was capitalized or spaced. Deliberately no
// looser than that: an auto-ban on a near match would ban people for
// things the moderator never saw. Mirrored by normalizeBanText in the
// UI, which does the actual matching.
func normalizeAutoBanText(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}

func (s *autoBanStore) listLocked(scope string) *autoBanList {
	list := s.lists[scope]
	if list == nil {
		list = &autoBanList{}
		s.lists[scope] = list
	}
	if list.Records == nil {
		list.Records = make(map[string]*autoBanRecord)
	}
	return list
}

// has reports whether the list already holds an entry for key (a
// normalized text) with the given match mode.
func (l *autoBanList) has(key, match string) bool {
	for _, e := range l.Entries {
		if e.Match == match && normalizeAutoBanText(e.Text) == key {
			return true
		}
	}
	return false
}

// saveLocked persists every list. Failure is logged rather than
// returned: the change still applies for the life of this process.
func (s *autoBanStore) saveLocked() {
	if s.path == "" {
		return
	}
	data, err := json.Marshal(s.lists)
	if err == nil {
		err = writeFileAtomic(s.path, data)
	}
	if err != nil {
		log.Printf("auto-ban: could not save %s: %v", s.path, err)
	}
}

func (s *autoBanStore) entries(scope string) []autoBanEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []autoBanEntry{}
	if list := s.lists[scope]; list != nil {
		out = append(out, list.Entries...)
	}
	return out
}

// recordBan notes that userIDs were banned over text, returning how
// many different chatters that now makes and whether to offer adding
// the message to the auto-ban list.
func (s *autoBanStore) recordBan(scope, text string, userIDs []string) (count int, suggest bool) {
	key := normalizeAutoBanText(text)
	s.mu.Lock()
	defer s.mu.Unlock()

	list := s.listLocked(scope)
	rec := list.Records[key]
	if rec == nil {
		rec = &autoBanRecord{}
		list.Records[key] = rec
	}
	rec.Text = text
	rec.LastAt = time.Now().UnixMilli()
	for _, id := range userIDs {
		known := false
		for _, existing := range rec.UserIDs {
			if existing == id {
				known = true
				break
			}
		}
		if !known && len(rec.UserIDs) < autoBanMaxUsersPerRecord {
			rec.UserIDs = append(rec.UserIDs, id)
		}
	}

	if over := len(list.Records) - autoBanMaxRecords; over > 0 {
		keys := make([]string, 0, len(list.Records))
		for k := range list.Records {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { return list.Records[keys[i]].LastAt < list.Records[keys[j]].LastAt })
		for _, k := range keys[:over] {
			delete(list.Records, k)
		}
	}

	s.saveLocked()
	count = len(rec.UserIDs)
	return count, count >= autoBanSuggestThreshold && !rec.Dismissed && !list.has(key, autoBanMatchExact)
}

var errAutoBanListFull = errors.New("the auto-ban list is full — remove an entry first")

// add puts entry on the list. An entry for the same text and match
// mode that's already there is updated in place (its first-message
// setting can change) rather than duplicated.
func (s *autoBanStore) add(scope string, entry autoBanEntry) ([]autoBanEntry, error) {
	key := normalizeAutoBanText(entry.Text)
	s.mu.Lock()
	defer s.mu.Unlock()

	list := s.listLocked(scope)
	updated := false
	for i, e := range list.Entries {
		if e.Match == entry.Match && normalizeAutoBanText(e.Text) == key {
			list.Entries[i].FirstMessageOnly = entry.FirstMessageOnly
			updated = true
		}
	}
	if !updated {
		if len(list.Entries) >= autoBanMaxEntries {
			return nil, errAutoBanListFull
		}
		entry.AddedAt = time.Now().UnixMilli()
		list.Entries = append(list.Entries, entry)
	}
	s.saveLocked()
	return append([]autoBanEntry{}, list.Entries...), nil
}

func (s *autoBanStore) remove(scope, text, match string) []autoBanEntry {
	key := normalizeAutoBanText(text)
	s.mu.Lock()
	defer s.mu.Unlock()

	list := s.listLocked(scope)
	kept := list.Entries[:0]
	for _, e := range list.Entries {
		if e.Match != match || normalizeAutoBanText(e.Text) != key {
			kept = append(kept, e)
		}
	}
	list.Entries = kept
	// Taking a message off the list is the moderator saying they don't
	// want it auto-banned, so don't turn around and suggest it again.
	if rec := list.Records[key]; rec != nil && match == autoBanMatchExact {
		rec.Dismissed = true
	}
	s.saveLocked()
	return append([]autoBanEntry{}, list.Entries...)
}

func (s *autoBanStore) dismiss(scope, text string) {
	key := normalizeAutoBanText(text)
	s.mu.Lock()
	defer s.mu.Unlock()

	list := s.listLocked(scope)
	rec := list.Records[key]
	if rec == nil {
		rec = &autoBanRecord{Text: text, LastAt: time.Now().UnixMilli()}
		list.Records[key] = rec
	}
	rec.Dismissed = true
	s.saveLocked()
}

// youtubeChannelIDPattern loosely matches a YouTube channel ID
// ("UC" plus 22 URL-safe characters today) without pinning its length.
var youtubeChannelIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// autoBanScope resolves the list a request is about — the {platform}
// path segment, the caller's session on that platform, and the given
// channel (a Twitch/Kick channel name, or the broadcaster's channel ID
// on YouTube, whose live chat IDs change with every stream). It writes
// the error response itself and returns ok=false if the request can't
// be attributed to a signed-in account.
func (s *Server) autoBanScope(w http.ResponseWriter, r *http.Request, rawChannel string) (scope string, ok bool) {
	var account, channel string
	var err error

	platform := r.PathValue("platform")
	switch platform {
	case "twitch":
		if sess := s.sessionFromRequest(r); sess != nil {
			account = sess.UserID
		}
		channel, err = normalizeTwitchChannel(rawChannel)
	case "kick":
		if sess := s.kickSessionFromRequest(r); sess != nil {
			account = strconv.FormatInt(sess.UserID, 10)
		}
		channel, err = normalizeKickChannel(rawChannel)
	case "youtube":
		if sess := s.youtubeSessionFromRequest(r); sess != nil {
			account = sess.ChannelID
		}
		channel = strings.TrimSpace(rawChannel)
		if !youtubeChannelIDPattern.MatchString(channel) {
			err = errors.New("invalid youtube channel id")
		}
	default:
		http.Error(w, "unknown platform", http.StatusNotFound)
		return "", false
	}

	if account == "" {
		http.Error(w, "not authenticated", http.StatusUnauthorized)
		return "", false
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return "", false
	}
	return platform + ":" + account + ":" + channel, true
}

type autoBanRequestDTO struct {
	Channel string `json:"channel"`
	Text    string `json:"text"`
	// UserIDs is only read when recording a ban: the chatters banned
	// over Text.
	UserIDs []string `json:"userIds,omitempty"`
	// Match and FirstMessageOnly describe an entry being added (and
	// Match the one being removed); see autoBanEntry.
	Match            string `json:"match,omitempty"`
	FirstMessageOnly bool   `json:"firstMessageOnly,omitempty"`
}

type autoBanListDTO struct {
	Entries []autoBanEntry `json:"entries"`
}

type autoBanRecordedDTO struct {
	Count   int  `json:"count"`
	Suggest bool `json:"suggest"`
}

// decodeAutoBanRequest reads a request naming a channel and a message,
// resolving its list and validating the message. It writes the error
// response itself on failure.
func (s *Server) decodeAutoBanRequest(w http.ResponseWriter, r *http.Request) (scope string, req autoBanRequestDTO, ok bool) {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return "", req, false
	}
	scope, ok = s.autoBanScope(w, r, req.Channel)
	if !ok {
		return "", req, false
	}
	req.Text = strings.TrimSpace(req.Text)
	if normalizeAutoBanText(req.Text) == "" {
		http.Error(w, "text is required", http.StatusBadRequest)
		return "", req, false
	}
	if len([]rune(req.Text)) > autoBanMaxTextLength {
		http.Error(w, "text is too long", http.StatusBadRequest)
		return "", req, false
	}
	switch req.Match {
	case autoBanMatchExact:
	case "exact":
		req.Match = autoBanMatchExact
	case autoBanMatchContains:
		letters := strings.ReplaceAll(normalizeAutoBanText(req.Text), " ", "")
		if len([]rune(letters)) < autoBanMinContainsLength {
			http.Error(w, "a phrase to look for inside messages needs at least 4 characters", http.StatusBadRequest)
			return "", req, false
		}
	default:
		http.Error(w, "unknown match type", http.StatusBadRequest)
		return "", req, false
	}
	return scope, req, true
}

// handleGetAutoBanList returns the caller's auto-ban list for a channel.
func (s *Server) handleGetAutoBanList(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.autoBanScope(w, r, r.URL.Query().Get("channel"))
	if !ok {
		return
	}
	writeJSON(w, autoBanListDTO{Entries: s.autoBan.entries(scope)})
}

// handleRecordBanMessage notes the message a moderator just banned one
// or more chatters over, and says whether it's now been banned for
// often enough to offer auto-banning it.
func (s *Server) handleRecordBanMessage(w http.ResponseWriter, r *http.Request) {
	scope, req, ok := s.decodeAutoBanRequest(w, r)
	if !ok {
		return
	}
	if len(req.UserIDs) == 0 {
		http.Error(w, "userIds is required", http.StatusBadRequest)
		return
	}
	count, suggest := s.autoBan.recordBan(scope, req.Text, req.UserIDs)
	writeJSON(w, autoBanRecordedDTO{Count: count, Suggest: suggest})
}

func (s *Server) handleAddAutoBanEntry(w http.ResponseWriter, r *http.Request) {
	scope, req, ok := s.decodeAutoBanRequest(w, r)
	if !ok {
		return
	}
	entries, err := s.autoBan.add(scope, autoBanEntry{Text: req.Text, Match: req.Match, FirstMessageOnly: req.FirstMessageOnly})
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeJSON(w, autoBanListDTO{Entries: entries})
}

func (s *Server) handleRemoveAutoBanEntry(w http.ResponseWriter, r *http.Request) {
	scope, req, ok := s.decodeAutoBanRequest(w, r)
	if !ok {
		return
	}
	writeJSON(w, autoBanListDTO{Entries: s.autoBan.remove(scope, req.Text, req.Match)})
}

// handleDismissAutoBanSuggestion records that the moderator doesn't
// want a message auto-banned, so they aren't asked about it again.
func (s *Server) handleDismissAutoBanSuggestion(w http.ResponseWriter, r *http.Request) {
	scope, req, ok := s.decodeAutoBanRequest(w, r)
	if !ok {
		return
	}
	s.autoBan.dismiss(scope, req.Text)
	w.WriteHeader(http.StatusNoContent)
}
