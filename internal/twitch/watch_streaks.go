package twitch

import (
	"context"
	"fmt"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/gorilla/websocket"
)

// ircWebSocketURL is Twitch's legacy chat IRC endpoint, over WebSocket.
const ircWebSocketURL = "wss://irc-ws.chat.twitch.tv:443"

// WatchStreakEvent reports a viewer's watch streak milestone (Twitch's
// "N consecutive streams watched" celebration) — see
// ConnectWatchStreaks for why this needs its own IRC connection instead
// of arriving over the EventSub session everything else in this package
// uses.
type WatchStreakEvent struct {
	// ID is Twitch's ID for the notice (the IRC "id" tag).
	ID          string
	Login       string
	DisplayName string
	// Streak is how many consecutive streams the viewer has watched.
	Streak int
	// Message is the optional chat message the viewer shared along with
	// their streak; empty when they shared it without one.
	Message string
	// Fragments breaks Message into text and emote pieces, the same
	// shape EventSub hands over for an ordinary chat message. Nil when
	// the message has no emotes (or there's no message).
	Fragments []Fragment
}

// WatchStreakSession is a live, anonymous, read-only Twitch IRC
// connection open for the sole purpose of catching watch-streak
// USERNOTICEs. The zero value is not usable; construct with
// ConnectWatchStreaks.
type WatchStreakSession struct {
	conn      *websocket.Conn
	events    chan WatchStreakEvent
	closed    chan struct{}
	closeOnce sync.Once
}

// ConnectWatchStreaks opens an anonymous, read-only Twitch IRC
// connection and joins channelLogin's chat, watching only for
// viewermilestone/watch-streak USERNOTICEs and discarding everything
// else Twitch sends over it (regular chat messages included — those
// still come from the EventSub session elsewhere in this package).
//
// This is a deliberate, narrow exception to the rest of this package
// being EventSub-only (see the package doc on client.go): as of 2026,
// Twitch's EventSub API has no equivalent event for watch streaks —
// they're only ever delivered as a legacy IRC USERNOTICE
// (msg-id=viewermilestone, msg-param-category=watch-streak). See
// https://discuss.dev.twitch.com/t/watch-streaks-via-eventsub/64429.
// No access token is needed: Twitch IRC still allows fully anonymous
// read access the old way, unlike EventSub's channel.chat.message
// subscriptions which need the signed-in viewer's token.
//
// The returned session does not reconnect on its own — like the
// AutoMod queue subscription elsewhere in this app, a dropped
// connection here should be treated as "no more watch-streak
// callouts for this chat session", not a reason to fail chat itself.
func ConnectWatchStreaks(ctx context.Context, channelLogin string) (*WatchStreakSession, error) {
	return connectWatchStreaksTo(ctx, ircWebSocketURL, channelLogin)
}

// connectWatchStreaksTo is ConnectWatchStreaks against an arbitrary URL,
// split out so tests can point it at a local fake IRC server instead of
// Twitch's own.
func connectWatchStreaksTo(ctx context.Context, url, channelLogin string) (*WatchStreakSession, error) {
	dialCtx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()

	conn, _, err := websocket.DefaultDialer.DialContext(dialCtx, url, nil)
	if err != nil {
		return nil, fmt.Errorf("twitch: irc: dial: %w", err)
	}

	// Anonymous login: any password works for "justinfan" nicks, Twitch
	// IRC's long-standing read-only anonymous access.
	// https://dev.twitch.tv/docs/irc/authenticate-bot/#getting-an-access-token
	nick := fmt.Sprintf("justinfan%d", rand.IntN(100000))
	for _, line := range []string{
		"CAP REQ :twitch.tv/tags twitch.tv/commands",
		"PASS SCHMOOPIIE",
		"NICK " + nick,
		"JOIN #" + channelLogin,
	} {
		if err := conn.WriteMessage(websocket.TextMessage, []byte(line)); err != nil {
			conn.Close()
			return nil, fmt.Errorf("twitch: irc: sending %q: %w", line, err)
		}
	}

	s := &WatchStreakSession{
		conn:   conn,
		events: make(chan WatchStreakEvent),
		closed: make(chan struct{}),
	}
	go s.readLoop()
	return s, nil
}

// Events returns the channel watch-streak milestones are delivered on.
// It's closed when the session ends, whether from Close, a read error,
// or the connection being dropped from the Twitch end.
func (s *WatchStreakSession) Events() <-chan WatchStreakEvent {
	return s.events
}

// Close ends the session.
func (s *WatchStreakSession) Close() error {
	s.closeOnce.Do(func() { close(s.closed) })
	return s.conn.Close()
}

func (s *WatchStreakSession) readLoop() {
	defer close(s.events)

	for {
		_, data, err := s.conn.ReadMessage()
		if err != nil {
			return
		}
		// Twitch can batch multiple IRC lines into one WebSocket frame,
		// separated by CRLF.
		for _, line := range strings.Split(string(data), "\r\n") {
			if !s.handleLine(line) {
				return
			}
		}
	}
}

// handleLine processes a single raw IRC line, returning false if the
// session should stop reading (Close was called while handling it).
func (s *WatchStreakSession) handleLine(line string) bool {
	if line == "" {
		return true
	}
	if strings.HasPrefix(line, "PING") {
		_ = s.conn.WriteMessage(websocket.TextMessage, []byte("PONG :tmi.twitch.tv"))
		return true
	}

	tags, rest := parseIRCTags(line)
	if tags == nil {
		return true
	}
	// rest looks like ":tmi.twitch.tv USERNOTICE #channel :optional message".
	fields := strings.SplitN(rest, " ", 3)
	if len(fields) < 2 || fields[1] != "USERNOTICE" {
		return true
	}
	if tags["msg-id"] != "viewermilestone" || tags["msg-param-category"] != "watch-streak" {
		return true
	}
	streak, _ := strconv.Atoi(tags["msg-param-value"])
	// fields[2], when present, is "#channel" optionally followed by
	// " :<the viewer's shared message>".
	var message string
	var fragments []Fragment
	if len(fields) == 3 {
		if _, msg, ok := strings.Cut(fields[2], " :"); ok {
			// Emote positions index into the message exactly as sent, so
			// they're resolved before any trimming.
			fragments = ircEmoteFragments(msg, tags["emotes"])
			message = strings.TrimSpace(msg)
		}
	}
	event := WatchStreakEvent{
		ID:          tags["id"],
		Login:       tags["login"],
		DisplayName: tags["display-name"],
		Streak:      streak,
		Message:     message,
		Fragments:   fragments,
	}
	select {
	case s.events <- event:
		return true
	case <-s.closed:
		return false
	}
}

// ircEmoteFragments splits message into text and emote Fragments using
// an IRC "emotes" tag — "<id>:<start>-<end>,<start>-<end>/<id>:..." with
// inclusive positions counted in Unicode code points, not bytes — so an
// IRC-delivered message can be rendered the same way as an EventSub one,
// which arrives pre-segmented. Returns nil when the tag names no usable
// emote; ranges that are malformed, out of bounds, or overlapping are
// skipped rather than trusted.
// https://dev.twitch.tv/docs/irc/tags/#privmsg-tags
func ircEmoteFragments(message, emotesTag string) []Fragment {
	if emotesTag == "" {
		return nil
	}
	runes := []rune(message)

	type span struct {
		start, end int // inclusive rune positions
		id         string
	}
	var spans []span
	for _, emote := range strings.Split(emotesTag, "/") {
		id, positions, ok := strings.Cut(emote, ":")
		if !ok || id == "" {
			continue
		}
		for _, pos := range strings.Split(positions, ",") {
			startStr, endStr, ok := strings.Cut(pos, "-")
			if !ok {
				continue
			}
			start, err1 := strconv.Atoi(startStr)
			end, err2 := strconv.Atoi(endStr)
			if err1 != nil || err2 != nil || start < 0 || end < start || end >= len(runes) {
				continue
			}
			spans = append(spans, span{start: start, end: end, id: id})
		}
	}
	if len(spans) == 0 {
		return nil
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })

	var out []Fragment
	next := 0
	for _, sp := range spans {
		if sp.start < next {
			continue
		}
		if sp.start > next {
			out = append(out, Fragment{Type: "text", Text: string(runes[next:sp.start])})
		}
		out = append(out, Fragment{
			Type:  "emote",
			Text:  string(runes[sp.start : sp.end+1]),
			Emote: &FragmentEmote{ID: sp.id},
		})
		next = sp.end + 1
	}
	if next < len(runes) {
		out = append(out, Fragment{Type: "text", Text: string(runes[next:])})
	}
	return out
}

// parseIRCTags splits an IRCv3-tagged line ("@k1=v1;k2=v2 :rest...")
// into its decoded tags and everything after the tag block. Returns a
// nil map (and the line unchanged) for a line with no tag block at all
// — PING and a handful of other Twitch IRC lines never carry one.
func parseIRCTags(line string) (map[string]string, string) {
	if !strings.HasPrefix(line, "@") {
		return nil, line
	}
	sp := strings.IndexByte(line, ' ')
	if sp < 0 {
		return nil, ""
	}
	tags := make(map[string]string)
	for _, pair := range strings.Split(line[1:sp], ";") {
		k, v, _ := strings.Cut(pair, "=")
		tags[k] = unescapeIRCTagValue(v)
	}
	return tags, line[sp+1:]
}

// unescapeIRCTagValue undoes IRCv3 tag-value escaping (\s -> space, and
// so on) — see https://ircv3.net/specs/extensions/message-tags#escaping-values.
func unescapeIRCTagValue(v string) string {
	if !strings.ContainsRune(v, '\\') {
		return v
	}
	var b strings.Builder
	b.Grow(len(v))
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c != '\\' || i == len(v)-1 {
			b.WriteByte(c)
			continue
		}
		i++
		switch v[i] {
		case 's':
			b.WriteByte(' ')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case ':':
			b.WriteByte(';')
		case '\\':
			b.WriteByte('\\')
		default:
			b.WriteByte(v[i])
		}
	}
	return b.String()
}
