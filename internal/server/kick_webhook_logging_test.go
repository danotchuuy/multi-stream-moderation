package server

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// captureLog redirects the standard logger for the rest of the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(prev) })
	return &buf
}

// signedKickWebhook builds a delivery signed the way Kick signs them.
func signedKickWebhook(t *testing.T, priv *rsa.PrivateKey, eventType, messageID, timestamp, body string) *http.Request {
	t.Helper()
	hashed := sha256.Sum256([]byte(messageID + "." + timestamp + "." + body))
	sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA256, hashed[:])
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/kick/webhook", strings.NewReader(body))
	req.Header.Set("Kick-Event-Message-Id", messageID)
	req.Header.Set("Kick-Event-Message-Timestamp", timestamp)
	req.Header.Set("Kick-Event-Type", eventType)
	req.Header.Set("Kick-Event-Signature", base64.StdEncoding.EncodeToString(sig))
	return req
}

func newKickWebhookTestServer(t *testing.T) (*Server, *rsa.PrivateKey) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s := newKickBanTestServer()
	// fetchedAt is recent, so a bad signature can't send the test off to
	// fetch Kick's real key.
	s.kickPublicKey = &kickPublicKeyCache{key: &priv.PublicKey, fetchedAt: time.Now()}
	s.kickHub = newKickHub()
	s.kickNoticeHistory = newChatHistoryCache[int64, kickSavedNotice](noticeHistoryLimit, func(n kickSavedNotice) string { return n.Meta.EventID })
	s.kickWebhookIDs = newRecentIDs(16)
	return s, priv
}

func kickChatBody(createdAt string) string {
	return `{"message_id":"m1","broadcaster":{"user_id":7,"channel_slug":"chan"},"sender":{"user_id":9,"username":"viewer"},"content":"hello","created_at":"` + createdAt + `"}`
}

func TestKickWebhookOnTimeDeliveryIsQuiet(t *testing.T) {
	s, priv := newKickWebhookTestServer(t)
	logs := captureLog(t)

	now := time.Now().UTC().Format(time.RFC3339)
	rec := httptest.NewRecorder()
	s.handleKickWebhook(rec, signedKickWebhook(t, priv, kickEventMessageSent, "d1", now, kickChatBody(now)))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if logs.Len() != 0 {
		t.Errorf("an on-time delivery should log nothing, got: %s", logs)
	}
}

func TestKickWebhookLogsRejections(t *testing.T) {
	s, priv := newKickWebhookTestServer(t)
	now := time.Now().UTC().Format(time.RFC3339)

	t.Run("bad signature", func(t *testing.T) {
		logs := captureLog(t)
		req := signedKickWebhook(t, priv, kickEventMessageSent, "d-bad", now, kickChatBody(now))
		req.Header.Set("Kick-Event-Signature", base64.StdEncoding.EncodeToString([]byte("not a signature")))
		rec := httptest.NewRecorder()
		s.handleKickWebhook(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
		for _, want := range []string{"answered 401", "invalid signature", `type="chat.message.sent"`, `id="d-bad"`} {
			if !strings.Contains(logs.String(), want) {
				t.Errorf("log %q is missing %q", logs, want)
			}
		}
	})

	t.Run("missing headers", func(t *testing.T) {
		logs := captureLog(t)
		req := httptest.NewRequest(http.MethodPost, "/api/kick/webhook", strings.NewReader("{}"))
		req.Header.Set("Kick-Event-Type", kickEventMessageSent)
		rec := httptest.NewRecorder()
		s.handleKickWebhook(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if !strings.Contains(logs.String(), "answered 400 (missing signature headers)") {
			t.Errorf("log = %q, want the 400 and its reason", logs)
		}
	})
}

func TestKickWebhookLogsLateAndRepeatedDeliveries(t *testing.T) {
	s, priv := newKickWebhookTestServer(t)
	logs := captureLog(t)

	// The header says "just now" (as it might on a retry); the payload
	// says the message is three minutes old. The older one counts.
	now := time.Now().UTC().Format(time.RFC3339)
	sent := time.Now().Add(-3 * time.Minute).UTC().Format(time.RFC3339)
	deliver := func() {
		rec := httptest.NewRecorder()
		s.handleKickWebhook(rec, signedKickWebhook(t, priv, kickEventMessageSent, "d-late", now, kickChatBody(sent)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	}

	deliver()
	first := logs.String()
	if !strings.Contains(first, "arrived 3m") || !strings.Contains(first, `id="d-late"`) || !strings.Contains(first, "redelivery=false") {
		t.Errorf("first delivery log = %q, want a late arrival of about 3m", first)
	}
	if strings.Contains(first, "redelivered") {
		t.Errorf("first delivery was logged as a redelivery: %q", first)
	}

	logs.Reset()
	deliver()
	second := logs.String()
	if !strings.Contains(second, "webhook redelivered") || !strings.Contains(second, "redelivery=true") {
		t.Errorf("second delivery log = %q, want it marked as a redelivery", second)
	}
}

// A run of bad signatures must not put a fetch of Kick's key in front
// of every webhook.
func TestKickPublicKeyIsNotRefetchedOnEveryBadSignature(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cache := &kickPublicKeyCache{key: &priv.PublicKey, fetchedAt: time.Now()}

	// A cancelled context makes any real fetch fail at once, so getting
	// the cached key back proves none was attempted.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	key, err := cache.get(ctx, true)
	if err != nil || key != &priv.PublicKey {
		t.Fatalf("get(forceRefresh) = (%v, %v), want the cached key and no fetch", key, err)
	}

	// Once the key is old enough, a forced refresh does go to Kick.
	cache.fetchedAt = time.Now().Add(-2 * kickPublicKeyRefreshInterval)
	if _, err := cache.get(ctx, true); err == nil {
		t.Error("an old key should have been refetched (and failed on the cancelled context)")
	}
}

func TestRecentIDsForgetsOldest(t *testing.T) {
	ids := newRecentIDs(2)
	if ids.seenBefore("a") || ids.seenBefore("b") {
		t.Fatal("new IDs reported as seen")
	}
	if !ids.seenBefore("a") {
		t.Error("a should be remembered")
	}
	ids.seenBefore("c") // pushes out a
	if ids.seenBefore("a") {
		t.Error("a should have been forgotten once the limit was passed")
	}
	var none *recentIDs
	if none.seenBefore("x") {
		t.Error("a nil recentIDs should remember nothing")
	}
}
