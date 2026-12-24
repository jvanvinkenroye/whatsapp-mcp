package main

import (
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types"
)

func TestChatInfoIsStoredAndKeepsNames(t *testing.T) {
	store := newTestStore(t)
	parent := types.NewJID("99", types.GroupServer)
	group := &types.GroupInfo{JID: testGroup}
	group.Name = "Gruppe"
	group.LinkedParentJID = parent
	group.IsDefaultSubGroup = true
	community := &types.GroupInfo{JID: parent}
	community.Name = "Community"
	community.IsParent = true
	plain := &types.GroupInfo{JID: types.NewJID("3", types.GroupServer)}

	infos := []chatInfo{groupChatInfo(group), groupChatInfo(community), groupChatInfo(plain)}
	if err := store.StoreChatInfo(infos, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	infos[0].name = ""
	if err := store.StoreChatInfo(infos[:1], time.Unix(2, 0)); err != nil {
		t.Fatal(err)
	}

	var name, linked string
	var announcement bool
	row := store.db.QueryRow("SELECT name, community_jid, is_announcement FROM chat_info WHERE jid = ?", testGroup.String())
	if err := row.Scan(&name, &linked, &announcement); err != nil {
		t.Fatal(err)
	}
	if name != "Gruppe" || linked != parent.String() || !announcement {
		t.Errorf("got %q %q %v", name, linked, announcement)
	}
	var count int
	if err := store.db.QueryRow("SELECT count(*) FROM chat_info WHERE community_jid = ''").Scan(&count); err != nil || count != 2 {
		t.Errorf("chats without community: %d, %v", count, err)
	}
}

func TestUnnamedChannels(t *testing.T) {
	store := newTestStore(t)
	for _, jid := range []string{"1@newsletter", "2@newsletter", "3@newsletter", "4@g.us"} {
		if err := store.StoreChat(jid, jid, time.Unix(1, 0)); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.StoreChatInfo([]chatInfo{{jid: "1@newsletter", name: "Kanal"}}, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	got, err := store.unnamedChannels(map[string]bool{"2@newsletter": true})
	if err != nil || len(got) != 1 || got[0].String() != "3@newsletter" {
		t.Errorf("got %v, %v", got, err)
	}
}
