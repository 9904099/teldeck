package tgclient

import (
	"strings"
	"time"

	"github.com/9904099/teldeck/internal/catalog"
	"github.com/gotd/td/telegram/query/dialogs"
	"github.com/gotd/td/telegram/query/messages"
	"github.com/gotd/td/tg"
)

func chatFromDialog(accountID string, archived bool, elem dialogs.Elem) (catalog.Chat, bool) {
	result := catalog.Chat{AccountID: accountID, Archived: archived, UpdatedAt: time.Now().UTC()}
	switch p := elem.Peer.(type) {
	case *tg.InputPeerChannel:
		channel, ok := elem.Entities.Channel(p.ChannelID)
		if !ok {
			return catalog.Chat{}, false
		}
		result.ID, result.AccessHash, result.Title, result.Username, result.Forum = channel.ID, channel.AccessHash, channel.Title, channel.Username, channel.Forum
		if channel.Broadcast {
			result.Kind = "channel"
		} else {
			result.Kind = "group"
		}
	case *tg.InputPeerChat:
		chat, ok := elem.Entities.Chat(p.ChatID)
		if !ok {
			return catalog.Chat{}, false
		}
		result.ID, result.Title, result.Kind = chat.ID, chat.Title, "group"
	case *tg.InputPeerUser:
		user, ok := elem.Entities.User(p.UserID)
		if !ok {
			return catalog.Chat{}, false
		}
		result.ID, result.AccessHash, result.Username, result.Kind = user.ID, user.AccessHash, user.Username, "user"
		result.Title = strings.TrimSpace(user.FirstName + " " + user.LastName)
		if result.Title == "" {
			result.Title = user.Username
		}
	default:
		return catalog.Chat{}, false
	}
	return result, result.Title != ""
}

func messageFromMessage(accountID string, chatID int64, elem messages.Elem) (catalog.Message, bool) {
	msg, ok := elem.Msg.(*tg.Message)
	if !ok {
		return catalog.Message{}, false
	}
	result := catalog.Message{AccountID: accountID, ChatID: chatID, ID: int64(msg.ID), Text: msg.Message, Date: time.Unix(int64(msg.Date), 0).UTC(), Outgoing: msg.Out}
	if from, ok := msg.GetFromID(); ok {
		switch p := from.(type) {
		case *tg.PeerUser:
			result.SenderID = p.UserID
			if user := elem.Entities.Users()[p.UserID]; user != nil {
				result.SenderName = strings.TrimSpace(user.FirstName + " " + user.LastName)
				if result.SenderName == "" {
					result.SenderName = user.Username
				}
			}
		case *tg.PeerChannel:
			result.SenderID = p.ChannelID
			if channel := elem.Entities.Channels()[p.ChannelID]; channel != nil {
				result.SenderName = channel.Title
			}
		case *tg.PeerChat:
			result.SenderID = p.ChatID
			if chat := elem.Entities.Chats()[p.ChatID]; chat != nil {
				result.SenderName = chat.Title
			}
		}
	}
	if reply, ok := msg.GetReplyTo(); ok {
		if h, ok := reply.(*tg.MessageReplyHeader); ok && h.ForumTopic {
			if top, ok := h.GetReplyToTopID(); ok {
				result.TopicID = int64(top)
			} else {
				result.TopicID = int64(h.ReplyToMsgID)
			}
		}
	}
	return result, true
}

func mediaFromMessage(accountID string, chatID int64, elem messages.Elem) (catalog.Media, bool) {
	msg, ok := elem.Msg.(*tg.Message)
	if !ok {
		return catalog.Media{}, false
	}
	file, ok := elem.File()
	if !ok {
		return catalog.Media{}, false
	}
	result := catalog.Media{AccountID: accountID, ChatID: chatID, MessageID: int64(msg.ID), FileName: file.Name, Caption: msg.Message, MIMEType: file.MIMEType, Date: time.Unix(int64(msg.Date), 0).UTC()}
	if from, ok := msg.GetFromID(); ok {
		switch p := from.(type) {
		case *tg.PeerUser:
			result.SenderID = p.UserID
		case *tg.PeerChannel:
			result.SenderID = p.ChannelID
		case *tg.PeerChat:
			result.SenderID = p.ChatID
		}
	}
	if reply, ok := msg.GetReplyTo(); ok {
		if h, ok := reply.(*tg.MessageReplyHeader); ok && h.ForumTopic {
			if top, ok := h.GetReplyToTopID(); ok {
				result.TopicID = int64(top)
			} else {
				result.TopicID = int64(h.ReplyToMsgID)
			}
		}
	}
	switch loc := file.Location.(type) {
	case *tg.InputDocumentFileLocation:
		result.LocationType, result.FileID, result.AccessHash, result.FileReference = "document", loc.ID, loc.AccessHash, append([]byte(nil), loc.FileReference...)
		doc, ok := elem.Document()
		if !ok {
			return catalog.Media{}, false
		}
		result.Size, result.DCID = doc.Size, doc.DCID
		result.MediaType = documentType(doc)
	case *tg.InputPhotoFileLocation:
		result.LocationType, result.FileID, result.AccessHash, result.FileReference, result.ThumbSize = "photo", loc.ID, loc.AccessHash, append([]byte(nil), loc.FileReference...), loc.ThumbSize
		photo, ok := elem.Photo()
		if !ok {
			return catalog.Media{}, false
		}
		result.DCID, result.MediaType = photo.DCID, "photo"
		result.Size = photoSize(photo, loc.ThumbSize)
	default:
		return catalog.Media{}, false
	}
	return result, result.Size >= 0
}

func documentType(doc *tg.Document) string {
	for _, attr := range doc.Attributes {
		switch a := attr.(type) {
		case *tg.DocumentAttributeSticker:
			return "sticker"
		case *tg.DocumentAttributeAnimated:
			return "gif"
		case *tg.DocumentAttributeAudio:
			if a.Voice {
				return "voice"
			}
			return "audio"
		case *tg.DocumentAttributeVideo:
			if a.RoundMessage {
				return "round_video"
			}
			return "video"
		}
	}
	switch {
	case strings.HasPrefix(doc.MimeType, "video/"):
		return "video"
	case strings.HasPrefix(doc.MimeType, "audio/"):
		return "audio"
	case strings.HasPrefix(doc.MimeType, "image/"):
		return "photo"
	default:
		return "document"
	}
}

func photoSize(photo *tg.Photo, thumb string) int64 {
	for _, size := range photo.Sizes {
		switch s := size.(type) {
		case *tg.PhotoSize:
			if s.Type == thumb {
				return int64(s.Size)
			}
		case *tg.PhotoCachedSize:
			if s.Type == thumb {
				return int64(len(s.Bytes))
			}
		case *tg.PhotoSizeProgressive:
			if s.Type == thumb && len(s.Sizes) > 0 {
				return int64(s.Sizes[len(s.Sizes)-1])
			}
		}
	}
	return 0
}

func inputPeer(id int64, kind string, accessHash int64) tg.InputPeerClass {
	switch kind {
	case "channel":
		return &tg.InputPeerChannel{ChannelID: id, AccessHash: accessHash}
	case "group":
		if accessHash != 0 {
			return &tg.InputPeerChannel{ChannelID: id, AccessHash: accessHash}
		}
		return &tg.InputPeerChat{ChatID: id}
	default:
		return &tg.InputPeerUser{UserID: id, AccessHash: accessHash}
	}
}
