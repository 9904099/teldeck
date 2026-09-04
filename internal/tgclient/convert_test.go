package tgclient

import (
	"testing"
	"time"

	"github.com/gotd/td/telegram/message/peer"
	"github.com/gotd/td/telegram/query/dialogs"
	"github.com/gotd/td/telegram/query/messages"
	"github.com/gotd/td/tg"
)

func TestChatFromDialogPreservesPeerIdentityAndForumKind(t *testing.T) {
	channel := &tg.Channel{ID: 55, AccessHash: 77, Title: "影片频道", Username: "films", Broadcast: true, Forum: true}
	e := dialogs.Elem{Peer: &tg.InputPeerChannel{ChannelID: 55, AccessHash: 77}, Entities: peer.NewEntities(nil, nil, map[int64]*tg.Channel{55: channel})}
	got, ok := chatFromDialog("a", true, e)
	if !ok {
		t.Fatal("channel not converted")
	}
	if got.ID != 55 || got.AccessHash != 77 || got.Title != "影片频道" || got.Username != "films" || got.Kind != "channel" || !got.Archived || !got.Forum {
		t.Fatalf("got=%+v", got)
	}
}

func TestMediaFromMessageExtractsDocumentLocationAndType(t *testing.T) {
	doc := &tg.Document{ID: 100, AccessHash: 200, FileReference: []byte{1, 2}, Date: 10, MimeType: "video/mp4", Size: 4096, DCID: 4, Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: "clip.mp4"}}}
	msg := &tg.Message{ID: 9, PeerID: &tg.PeerChannel{ChannelID: 55}, FromID: &tg.PeerUser{UserID: 8}, Date: 20, Message: "海边", Media: &tg.MessageMediaDocument{Document: doc}}
	msg.SetFlags()
	got, ok := mediaFromMessage("a", 55, messages.Elem{Msg: msg})
	if !ok {
		t.Fatal("document not converted")
	}
	if got.MessageID != 9 || got.SenderID != 8 || got.FileName != "clip.mp4" || got.Caption != "海边" || got.MediaType != "video" || got.Size != 4096 || got.LocationType != "document" || got.FileID != 100 || got.AccessHash != 200 || got.DCID != 4 || string(got.FileReference) != "\x01\x02" || !got.Date.Equal(time.Unix(20, 0).UTC()) {
		t.Fatalf("got=%+v", got)
	}
}

func TestInputPeerFromCatalogChat(t *testing.T) {
	p := inputPeer(55, "channel", 77)
	ch, ok := p.(*tg.InputPeerChannel)
	if !ok || ch.ChannelID != 55 || ch.AccessHash != 77 {
		t.Fatalf("peer=%#v", p)
	}
	if _, ok := inputPeer(2, "group", 0).(*tg.InputPeerChat); !ok {
		t.Fatal("group peer type")
	}
	if _, ok := inputPeer(3, "user", 4).(*tg.InputPeerUser); !ok {
		t.Fatal("user peer type")
	}
}

func TestMessageFromMessageBuildsConversationBubble(t *testing.T) {
	user := &tg.User{ID: 8, FirstName: "Alice", LastName: "Chen"}
	msg := &tg.Message{ID: 9, Out: true, PeerID: &tg.PeerChannel{ChannelID: 55}, FromID: &tg.PeerUser{UserID: 8}, Date: 20, Message: "对话正文"}
	msg.SetFlags()
	got, ok := messageFromMessage("a", 55, messages.Elem{Msg: msg, Entities: peer.NewEntities(map[int64]*tg.User{8: user}, nil, nil)})
	if !ok || got.ID != 9 || got.SenderID != 8 || got.SenderName != "Alice Chen" || got.Text != "对话正文" || !got.Outgoing {
		t.Fatalf("got=%+v ok=%v", got, ok)
	}
}
