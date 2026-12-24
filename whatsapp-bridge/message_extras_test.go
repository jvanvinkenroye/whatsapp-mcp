package main

import (
	"testing"
	"time"

	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

var (
	testGroup = types.NewJID("1-2", types.GroupServer)
	testAlice = types.NewJID("111", types.DefaultUserServer)
	testBob   = types.NewJID("222", types.DefaultUserServer)
)

func newTestStore(t *testing.T) *MessageStore {
	t.Helper()
	t.Setenv("WA_DATA_DIR", t.TempDir())
	store, err := NewMessageStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func testEvent(sender types.JID, at int64, msg *waProto.Message) *events.Message {
	evt := &events.Message{RawMessage: msg}
	evt.Info.ID = "EVENT"
	evt.Info.Chat, evt.Info.Sender = testGroup, sender
	evt.Info.Timestamp = time.Unix(at, 0)
	return evt.UnwrapRaw()
}

func queryString(t *testing.T, store *MessageStore, query string) string {
	t.Helper()
	var value string
	if err := store.db.QueryRow(query).Scan(&value); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return value
}

func reactionTo(id, emoji string) *waProto.Message {
	return &waProto.Message{ReactionMessage: &waE2E.ReactionMessage{
		Key: &waCommon.MessageKey{ID: proto.String(id)}, Text: proto.String(emoji)}}
}

func TestCaptions(t *testing.T) {
	doc := &waE2E.DocumentMessage{Caption: proto.String("doc")}
	wrapped := &waProto.Message{DocumentWithCaptionMessage: &waE2E.FutureProofMessage{
		Message: &waProto.Message{DocumentMessage: doc}}}
	for want, msg := range map[string]*waProto.Message{
		"img": {ImageMessage: &waE2E.ImageMessage{Caption: proto.String("img")}},
		"vid": {VideoMessage: &waE2E.VideoMessage{Caption: proto.String("vid")}},
		"doc": wrapped,
		"txt": {Conversation: proto.String("txt")},
		"":    {},
	} {
		if got := extractTextContent(testEvent(testAlice, 1, msg).Message); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestReactionsKeepNewestState(t *testing.T) {
	store := newTestStore(t)
	for _, r := range []struct {
		sender types.JID
		at     int64
		emoji  string
	}{{testAlice, 10, "A"}, {testBob, 10, "B"}, {testAlice, 30, ""}, {testAlice, 20, "C"}} {
		if !storeControlMessage(nil, store, testEvent(r.sender, r.at, reactionTo("M", r.emoji))) {
			t.Fatal("reaction not recognised")
		}
	}
	got := queryString(t, store, "SELECT group_concat(emoji) FROM reactions WHERE emoji != ''")
	if got != "B" {
		t.Errorf("active reactions = %q, want only B", got)
	}
}

func TestEditAndRevokeKeepOriginal(t *testing.T) {
	store := newTestStore(t)
	chat := testGroup.String()
	if err := store.StoreChat(chat, "g", time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	if err := store.StoreMessage("M", chat, "111", "alt", time.Unix(1, 0), false,
		"", "", "", nil, nil, nil, 0); err != nil {
		t.Fatal(err)
	}
	key := &waCommon.MessageKey{ID: proto.String("M")}
	edit := &waProto.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: key,
		EditedMessage: &waProto.Message{Conversation: proto.String("neu")}}}
	revoke := &waProto.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type: waE2E.ProtocolMessage_REVOKE.Enum(), Key: key}}
	for _, msg := range []*waProto.Message{edit, edit, revoke} {
		if !storeControlMessage(nil, store, testEvent(testAlice, 5, msg)) {
			t.Fatal("control message not recognised")
		}
	}
	for query, want := range map[string]string{
		"SELECT content FROM messages":                   "alt",
		"SELECT group_concat(content) FROM edits":        "neu",
		"SELECT sender FROM revocations":                 testAlice.String(),
		"SELECT message_id FROM revocations WHERE 1 = 1": "M",
	} {
		if got := queryString(t, store, query); got != want {
			t.Errorf("%s = %q, want %q", query, got, want)
		}
	}
}

func TestHistoryEditIsRecognised(t *testing.T) {
	store := newTestStore(t)
	evt := testEvent(testAlice, 5, &waProto.Message{Conversation: proto.String("neu")})
	evt.Info.ID = "M"
	evt.SourceWebMsg = &waWeb.WebMessageInfo{Key: &waCommon.MessageKey{ID: proto.String("EDIT")}}
	if !storeControlMessage(nil, store, evt) {
		t.Fatal("edit not recognised")
	}
	if got := queryString(t, store, "SELECT message_id || content FROM edits"); got != "Mneu" {
		t.Errorf("edit = %q", got)
	}
}

func TestQuoteAndPlainMessage(t *testing.T) {
	store := newTestStore(t)
	msg := &waProto.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text: proto.String("ja"),
		ContextInfo: &waE2E.ContextInfo{
			StanzaID: proto.String("Q"), Participant: proto.String(testBob.String()),
			QuotedMessage: &waProto.Message{
				ImageMessage: &waE2E.ImageMessage{Caption: proto.String("Foto")}},
		}}}
	if storeControlMessage(nil, store, testEvent(testAlice, 1, msg)) {
		t.Fatal("reply treated as control message")
	}
	for _, m := range []*waProto.Message{msg, {Conversation: proto.String("x")}} {
		if err := store.storeQuote("M"+extractTextContent(m), "c", m); err != nil {
			t.Fatal(err)
		}
	}
	got := queryString(t, store,
		"SELECT group_concat(message_id||quoted_id||quoted_sender||quoted_text||quoted_media_type) FROM quotes")
	if want := "MjaQ" + testBob.String() + "Fotoimage"; got != want {
		t.Errorf("quote = %q, want %q", got, want)
	}
}

func TestHistoryReactions(t *testing.T) {
	store := newTestStore(t)
	info := testEvent(testAlice, 1, &waProto.Message{}).Info
	store.storeHistoryReactions(info, []*waWeb.Reaction{
		{Key: &waCommon.MessageKey{FromMe: proto.Bool(true)}, Text: proto.String("A")},
		{Key: &waCommon.MessageKey{Participant: proto.String("9@lid")}, Text: proto.String("B")},
	}, testBob)
	got := queryString(t, store,
		"SELECT group_concat(sender||emoji||is_from_me) FROM (SELECT * FROM reactions ORDER BY emoji)")
	if want := testBob.String() + "A1,9@lidB0"; got != want {
		t.Errorf("reactions = %q, want %q", got, want)
	}
}

func TestChannelMediaUsesDirectPath(t *testing.T) {
	for url, want := range map[string]string{
		"":                             "/o1/v/abc?oe=1",
		"https://a.whatsapp.net":       "/o1/v/abc?oe=1",
		"https://mmg.whatsapp.net/x?y": "/x?y",
	} {
		img := &waE2E.ImageMessage{
			URL: proto.String(url), DirectPath: proto.String("/o1/v/abc?oe=1")}
		if got := extractDirectPathFromURL(mediaURL(img)); got != want {
			t.Errorf("%q: direct path = %q, want %q", url, got, want)
		}
	}
}
