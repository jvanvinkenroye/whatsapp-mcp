package main

import (
	"context"
	"database/sql"
	"log/slog"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// chat_info holds what WhatsApp knows about groups and channels beyond the
// messages. It is separate from chats, whose names are only set once.
const chatInfoSchema = `
	CREATE TABLE IF NOT EXISTS chat_info (
		jid TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		community_jid TEXT NOT NULL, -- empty: not part of a community
		is_community BOOLEAN NOT NULL,
		is_announcement BOOLEAN NOT NULL,
		updated_at TIMESTAMP NOT NULL
	);
`

const chatInfoInterval = 6 * time.Hour

type chatInfo struct {
	jid          string
	name         string
	community    string
	isCommunity  bool
	announcement bool
}

func createChatInfoTable(db *sql.DB) error {
	_, err := db.Exec(chatInfoSchema)
	return err
}

func groupChatInfo(group *types.GroupInfo) chatInfo {
	info := chatInfo{
		jid:          group.JID.String(),
		name:         group.Name,
		isCommunity:  group.IsParent,
		announcement: group.IsDefaultSubGroup,
	}
	if !group.LinkedParentJID.IsEmpty() {
		info.community = group.LinkedParentJID.String()
	}
	return info
}

// StoreChatInfo keeps entries of chats the user has left, and known names if
// WhatsApp sends none.
func (store *MessageStore) StoreChatInfo(infos []chatInfo, at time.Time) error {
	tx, err := store.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, info := range infos {
		if _, err := tx.Exec(`
			INSERT INTO chat_info VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (jid) DO UPDATE SET
				name = coalesce(nullif(excluded.name, ''), name),
				community_jid = excluded.community_jid,
				is_community = excluded.is_community,
				is_announcement = excluded.is_announcement,
				updated_at = excluded.updated_at`,
			info.jid, info.name, info.community, info.isCommunity, info.announcement, at,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// unnamedChannels lists archived channels that are not in known.
func (store *MessageStore) unnamedChannels(known map[string]bool) ([]types.JID, error) {
	rows, err := store.db.Query(`
		SELECT jid FROM chats WHERE jid LIKE '%@newsletter'
		AND jid NOT IN (SELECT jid FROM chat_info WHERE name != '')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var channels []types.JID
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if jid, err := types.ParseJID(raw); err == nil && !known[raw] {
			channels = append(channels, jid)
		}
	}
	return channels, rows.Err()
}

func refreshChatInfo(ctx context.Context, client *whatsmeow.Client, store *MessageStore) {
	var infos []chatInfo
	known := map[string]bool{}
	add := func(info chatInfo) {
		info.name = strings.TrimSpace(info.name)
		known[info.jid] = true
		infos = append(infos, info)
	}

	groups, err := client.GetJoinedGroups(ctx)
	if err != nil {
		slog.Warn("failed to fetch groups", "err", err)
	}
	for _, group := range groups {
		add(groupChatInfo(group))
	}
	// Members of a single group do not always get the community itself.
	for _, group := range groups {
		parent := group.LinkedParentJID
		if parent.IsEmpty() || known[parent.String()] {
			continue
		}
		known[parent.String()] = true
		if info, err := client.GetGroupInfo(ctx, parent); err != nil {
			slog.Warn("failed to fetch community", "err", err)
		} else {
			add(groupChatInfo(info))
		}
	}

	channels, err := client.GetSubscribedNewsletters(ctx)
	if err != nil {
		slog.Warn("failed to fetch channels", "err", err)
	}
	for _, channel := range channels {
		add(chatInfo{jid: channel.ID.String(), name: channel.ThreadMeta.Name.Text})
	}
	unnamed, err := store.unnamedChannels(known)
	if err != nil {
		slog.Warn("failed to list channels", "err", err)
	}
	for _, jid := range unnamed {
		if info, err := client.GetNewsletterInfo(ctx, jid); err != nil {
			slog.Warn("failed to fetch channel", "err", err)
		} else if info != nil {
			add(chatInfo{jid: jid.String(), name: info.ThreadMeta.Name.Text})
		}
	}

	if err := store.StoreChatInfo(infos, time.Now()); err != nil {
		slog.Warn("failed to store chat info", "err", err)
		return
	}
	slog.Info("chat info updated", "groups", len(groups), "chats", len(infos))
}

// keepChatInfoFresh runs until ctx ends.
func keepChatInfoFresh(ctx context.Context, client *whatsmeow.Client, store *MessageStore) {
	ticker := time.NewTicker(chatInfoInterval)
	defer ticker.Stop()
	for {
		refreshChatInfo(ctx, client, store)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
