package main

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/binary/proto"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Quotes, reactions, edits and revocations live in their own tables: messages
// rows are written with INSERT OR REPLACE, which would drop extra columns.
const extrasSchema = `
	CREATE TABLE IF NOT EXISTS quotes (
		message_id TEXT NOT NULL,
		chat_jid TEXT NOT NULL,
		quoted_id TEXT NOT NULL,
		quoted_sender TEXT NOT NULL,
		quoted_text TEXT NOT NULL,
		quoted_media_type TEXT NOT NULL,
		PRIMARY KEY (message_id, chat_jid)
	);
	CREATE TABLE IF NOT EXISTS reactions (
		message_id TEXT NOT NULL,
		chat_jid TEXT NOT NULL,
		sender TEXT NOT NULL,
		is_from_me BOOLEAN NOT NULL,
		emoji TEXT NOT NULL, -- empty: reaction was removed
		timestamp TIMESTAMP NOT NULL,
		PRIMARY KEY (message_id, chat_jid, sender)
	);
	CREATE TABLE IF NOT EXISTS edits (
		message_id TEXT NOT NULL,
		chat_jid TEXT NOT NULL,
		sender TEXT NOT NULL,
		is_from_me BOOLEAN NOT NULL,
		content TEXT NOT NULL,
		timestamp TIMESTAMP NOT NULL,
		PRIMARY KEY (message_id, chat_jid, sender, timestamp)
	);
	CREATE TABLE IF NOT EXISTS revocations (
		message_id TEXT NOT NULL,
		chat_jid TEXT NOT NULL,
		sender TEXT NOT NULL,
		is_from_me BOOLEAN NOT NULL,
		timestamp TIMESTAMP NOT NULL,
		PRIMARY KEY (message_id, chat_jid)
	);
`

func createExtrasTables(db *sql.DB) error {
	_, err := db.Exec(extrasSchema)
	return err
}

// origin says who sent a reaction, edit or revocation, where and when.
type origin struct {
	chat   string
	sender string
	fromMe bool
	at     time.Time
}

func originOf(info types.MessageInfo) origin {
	return origin{
		chat:   info.Chat.String(),
		sender: info.Sender.ToNonAD().String(),
		fromMe: info.IsFromMe,
		at:     info.Timestamp,
	}
}

func (store *MessageStore) storeReaction(targetID, emoji string, o origin) error {
	// History sync may deliver an older state after a newer one.
	_, err := store.db.Exec(`
		INSERT INTO reactions (message_id, chat_jid, sender, is_from_me, emoji, timestamp)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (message_id, chat_jid, sender) DO UPDATE
		SET emoji = excluded.emoji, timestamp = excluded.timestamp
		WHERE unixepoch(excluded.timestamp) >= unixepoch(reactions.timestamp)`,
		targetID, o.chat, o.sender, o.fromMe, emoji, o.at)
	return err
}

func (store *MessageStore) storeEdit(targetID, content string, o origin) error {
	_, err := store.db.Exec(`
		INSERT OR IGNORE INTO edits (message_id, chat_jid, sender, is_from_me, content, timestamp)
		VALUES (?, ?, ?, ?, ?, ?)`,
		targetID, o.chat, o.sender, o.fromMe, content, o.at)
	return err
}

func (store *MessageStore) storeRevocation(targetID string, o origin) error {
	_, err := store.db.Exec(`
		INSERT OR IGNORE INTO revocations (message_id, chat_jid, sender, is_from_me, timestamp)
		VALUES (?, ?, ?, ?, ?)`,
		targetID, o.chat, o.sender, o.fromMe, o.at)
	return err
}

// contextInfoOf returns the reply context of the message kinds we archive.
func contextInfoOf(msg *waProto.Message) *waE2E.ContextInfo {
	for _, m := range []interface{ GetContextInfo() *waE2E.ContextInfo }{
		msg.GetExtendedTextMessage(), msg.GetImageMessage(), msg.GetVideoMessage(),
		msg.GetAudioMessage(), msg.GetDocumentMessage(),
	} {
		// Generated getters are safe to call on nil messages.
		if info := m.GetContextInfo(); info != nil {
			return info
		}
	}
	return nil
}

// storeQuote remembers which message msg replies to, if any.
func (store *MessageStore) storeQuote(messageID, chatJID string, msg *waProto.Message) error {
	info := contextInfoOf(msg)
	if info.GetStanzaID() == "" || info.GetQuotedMessage() == nil {
		return nil
	}
	quoted := (&events.Message{RawMessage: info.GetQuotedMessage()}).UnwrapRaw().Message
	mediaType, _, _, _, _, _, _ := extractMediaInfo(quoted)
	_, err := store.db.Exec(`
		INSERT OR REPLACE INTO quotes
		(message_id, chat_jid, quoted_id, quoted_sender, quoted_text, quoted_media_type)
		VALUES (?, ?, ?, ?, ?, ?)`,
		messageID, chatJID, info.GetStanzaID(), info.GetParticipant(),
		extractTextContent(quoted), mediaType)
	return err
}

// storeControlMessage archives reactions, edits and revocations. It reports
// true if evt was one of them and must not be stored as a message of its own.
func storeControlMessage(client *whatsmeow.Client, store *MessageStore, evt *events.Message) bool {
	o := originOf(evt.Info)
	msg := evt.Message
	var err error

	// ParseWebMessage already replaces an edit by its content and target ID.
	if src := evt.SourceWebMsg; src != nil && src.GetKey().GetID() != evt.Info.ID {
		err = store.storeEdit(evt.Info.ID, extractTextContent(msg), o)
		return logExtra("edit", err)
	}

	if enc := msg.GetSecretEncryptedMessage(); enc != nil {
		if enc.GetSecretEncType() != waE2E.SecretEncryptedMessage_MESSAGE_EDIT {
			return false
		}
		plain, decErr := client.DecryptSecretEncryptedMessage(context.Background(), evt)
		if decErr != nil {
			return logExtra("encrypted edit", decErr)
		}
		if plain.GetProtocolMessage() == nil {
			err = store.storeEdit(enc.GetTargetMessageKey().GetID(), extractTextContent(plain), o)
			return logExtra("edit", err)
		}
		msg = plain
	}

	reaction := msg.GetReactionMessage()
	if msg.GetEncReactionMessage() != nil {
		var decErr error
		if reaction, decErr = client.DecryptReaction(context.Background(), evt); decErr != nil {
			return logExtra("encrypted reaction", decErr)
		}
		if reaction.Key == nil {
			reaction.Key = msg.GetEncReactionMessage().GetTargetMessageKey()
		}
	}
	if reaction != nil {
		err = store.storeReaction(reaction.GetKey().GetID(), reaction.GetText(), o)
		return logExtra("reaction", err)
	}

	protocol := msg.GetProtocolMessage()
	if protocol == nil {
		return false
	}
	switch protocol.GetType() {
	case waE2E.ProtocolMessage_REVOKE:
		err = store.storeRevocation(protocol.GetKey().GetID(), o)
		return logExtra("revocation", err)
	case waE2E.ProtocolMessage_MESSAGE_EDIT:
		err = store.storeEdit(
			protocol.GetKey().GetID(), extractTextContent(protocol.GetEditedMessage()), o)
		return logExtra("edit", err)
	}
	return false
}

func logExtra(kind string, err error) bool {
	if err != nil {
		slog.Warn("failed to store message extra", "kind", kind, "err", err)
	}
	return true
}

// storeHistoryReactions archives reactions attached to a history sync message.
func (store *MessageStore) storeHistoryReactions(
	info types.MessageInfo, reactions []*waWeb.Reaction, own types.JID,
) {
	for _, r := range reactions {
		at := info.Timestamp
		if ms := r.GetSenderTimestampMS(); ms > 0 {
			at = time.UnixMilli(ms)
		}
		o := origin{
			chat:   info.Chat.String(),
			sender: reactor(info.Chat, r.GetKey(), own),
			fromMe: r.GetKey().GetFromMe(),
			at:     at,
		}
		if err := store.storeReaction(info.ID, r.GetText(), o); err != nil {
			logExtra("reaction", err)
		}
	}
}

func reactor(chat types.JID, key *waCommon.MessageKey, own types.JID) string {
	switch {
	case key.GetFromMe():
		return own.ToNonAD().String()
	case key.GetParticipant() != "":
		return key.GetParticipant()
	default:
		return chat.String()
	}
}
