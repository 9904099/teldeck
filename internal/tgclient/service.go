package tgclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/9904099/teldeck/internal/account"
	"github.com/9904099/teldeck/internal/catalog"
	"github.com/9904099/teldeck/internal/downloader"
	"github.com/9904099/teldeck/internal/netproxy"
	"github.com/9904099/teldeck/internal/queue"
	"github.com/9904099/teldeck/internal/remote"
	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/telegram/dcs"
	tgquery "github.com/gotd/td/telegram/query"
	"github.com/gotd/td/telegram/query/messages"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

type State struct {
	AccountID   string    `json:"account_id"`
	Status      string    `json:"status"`
	QRURL       string    `json:"qr_url,omitempty"`
	QRExpires   time.Time `json:"qr_expires,omitempty"`
	UserID      int64     `json:"user_id,omitempty"`
	Username    string    `json:"username,omitempty"`
	DisplayName string    `json:"display_name,omitempty"`
	Error       string    `json:"error,omitempty"`
	Syncing     bool      `json:"syncing"`
	Scanned     int       `json:"scanned"`
}

type Service struct {
	ctx      context.Context
	accounts *account.Store
	catalog  *catalog.Store
	dataDir  string
	mu       sync.Mutex
	runners  map[string]*runner
}

type runner struct {
	credentials account.Credentials
	client      *telegram.Client
	raw         *tg.Client
	runCtx      context.Context
	cancel      context.CancelFunc
	loggedIn    qrlogin.LoggedIn
	ready       chan struct{}
	readyOnce   sync.Once
	mu          sync.RWMutex
	state       State
	qrRunning   bool
	phone       string
	codeHash    string
}

func NewService(ctx context.Context, accounts *account.Store, catalogStore *catalog.Store, dataDir string) *Service {
	return &Service{ctx: ctx, accounts: accounts, catalog: catalogStore, dataDir: dataDir, runners: map[string]*runner{}}
}

func (s *Service) Accounts() ([]account.Public, error)     { return s.accounts.List() }
func (s *Service) SaveAccount(c account.Credentials) error { return s.accounts.Save(c) }

// UpdateProxy 修改已有账号的代理地址并立即生效：已有连接会被停止，
// 下一次 Start 会用新凭据重建连接（前端保存代理后自动重新 Start）。
// proxyURL 为空表示清除代理、恢复直连。
func (s *Service) UpdateProxy(id, proxyURL string) (account.Public, error) {
	credentials, err := s.accounts.Load(id)
	if err != nil {
		return account.Public{}, err
	}
	proxyURL = strings.TrimSpace(proxyURL)
	if proxyURL != "" {
		// 复用建连时的同一套解析逻辑，提前拦下非法 scheme / 缺 host 的地址。
		if _, err := netproxy.DialFunc(proxyURL); err != nil {
			return account.Public{}, fmt.Errorf("proxy URL: %w", err)
		}
	}
	credentials.ProxyURL = proxyURL
	if err := s.accounts.Save(credentials); err != nil {
		return account.Public{}, err
	}
	s.mu.Lock()
	r := s.runners[id]
	delete(s.runners, id)
	s.mu.Unlock()
	// 与 Logout 相同的停止模式：旧 runner 退出后 Start 会创建新 runner。
	if r != nil && r.cancel != nil {
		r.cancel()
	}
	return credentials.Public(), nil
}

func (s *Service) Start(ctx context.Context, id string) (State, error) {
	s.mu.Lock()
	r := s.runners[id]
	if r == nil {
		credentials, err := s.accounts.Load(id)
		if err != nil {
			s.mu.Unlock()
			return State{}, err
		}
		created, err := s.newRunner(credentials)
		if err != nil {
			s.mu.Unlock()
			return State{}, err
		}
		r = created
		s.runners[id] = r
		go r.run(s.ctx)
	}
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return State{}, ctx.Err()
	case <-r.ready:
		return r.snapshot(), nil
	}
}

func (s *Service) newRunner(credentials account.Credentials) (*runner, error) {
	dial, err := netproxy.DialFunc(credentials.ProxyURL)
	if err != nil {
		return nil, err
	}
	dispatcher := tg.NewUpdateDispatcher()
	loggedIn := qrlogin.OnLoginToken(dispatcher)
	sessionDir := filepath.Join(s.dataDir, "sessions")
	if err := os.MkdirAll(sessionDir, 0o700); err != nil {
		return nil, err
	}
	sessionPath := filepath.Join(sessionDir, credentials.ID+".session")
	file, err := os.OpenFile(sessionPath, os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	if err := os.Chmod(sessionPath, 0o600); err != nil {
		return nil, err
	}
	r := &runner{credentials: credentials, loggedIn: loggedIn, ready: make(chan struct{}), state: State{AccountID: credentials.ID, Status: "connecting"}}
	r.client = telegram.NewClient(credentials.APIID, credentials.APIHash, telegram.Options{SessionStorage: &session.FileStorage{Path: sessionPath}, UpdateHandler: dispatcher, Resolver: dcs.Plain(dcs.PlainOptions{Dial: dcs.DialFunc(dial)})})
	return r, nil
}

func (r *runner) run(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	r.cancel = cancel
	err := r.client.Run(ctx, func(runCtx context.Context) error {
		r.mu.Lock()
		r.runCtx = runCtx
		r.raw = r.client.API()
		r.mu.Unlock()
		r.readyOnce.Do(func() { close(r.ready) })
		status, err := r.client.Auth().Status(runCtx)
		if err != nil {
			return err
		}
		if status.Authorized {
			r.setAuthorized(status.User)
		} else {
			r.setState(func(s *State) { s.Status = "awaiting_qr"; s.Error = "" })
		}
		<-runCtx.Done()
		return runCtx.Err()
	})
	r.readyOnce.Do(func() { close(r.ready) })
	if err != nil && !errors.Is(err, context.Canceled) {
		r.setState(func(s *State) { s.Status = "error"; s.Error = sanitizeError(err) })
	}
}

func (r *runner) setState(change func(*State)) { r.mu.Lock(); defer r.mu.Unlock(); change(&r.state) }
func (r *runner) snapshot() State              { r.mu.RLock(); defer r.mu.RUnlock(); return r.state }
func (r *runner) setQRToken(url string, expires time.Time) {
	r.setState(func(s *State) {
		if s.Status != "waiting_scan" {
			return
		}
		s.QRURL = url
		s.QRExpires = expires
	})
}
func (r *runner) setAuthorized(user *tg.User) {
	r.setState(func(s *State) {
		s.Status = "authorized"
		s.QRURL = ""
		s.QRExpires = time.Time{}
		s.Error = ""
		if user != nil {
			s.UserID = user.ID
			s.Username = user.Username
			s.DisplayName = strings.TrimSpace(user.FirstName + " " + user.LastName)
		}
	})
}

func (s *Service) Status(id string) State {
	s.mu.Lock()
	r := s.runners[id]
	s.mu.Unlock()
	if r == nil {
		return State{AccountID: id, Status: "stopped"}
	}
	return r.snapshot()
}

func (s *Service) StartQR(ctx context.Context, id string) (State, error) {
	if _, err := s.Start(ctx, id); err != nil {
		return State{}, err
	}
	s.mu.Lock()
	r := s.runners[id]
	s.mu.Unlock()
	r.mu.Lock()
	if r.qrRunning {
		state := r.state
		r.mu.Unlock()
		return state, nil
	}
	r.qrRunning = true
	runCtx := r.runCtx
	r.state.Status = "waiting_scan"
	r.state.Error = ""
	r.mu.Unlock()
	go func() {
		authorization, err := r.client.QR().Auth(runCtx, r.loggedIn, func(_ context.Context, token qrlogin.Token) error {
			r.setQRToken(token.URL(), token.Expires())
			return nil
		})
		r.mu.Lock()
		r.qrRunning = false
		r.mu.Unlock()
		if err != nil {
			if tgerr.Is(err, "SESSION_PASSWORD_NEEDED") {
				r.setState(func(s *State) { s.Status = "password_required"; s.QRURL = ""; s.Error = "" })
				return
			}
			if !errors.Is(err, context.Canceled) {
				r.setState(func(s *State) { s.Status = "error"; s.Error = sanitizeError(err) })
			}
			return
		}
		user, _ := authorization.User.AsNotEmpty()
		r.setAuthorized(user)
	}()
	return r.snapshot(), nil
}

func (s *Service) StartPhone(ctx context.Context, id, phone string) (State, error) {
	phone = strings.TrimSpace(phone)
	if !validPhone(phone) {
		return State{}, fmt.Errorf("phone must use international format, for example +8613800000000")
	}
	if _, err := s.Start(ctx, id); err != nil {
		return State{}, err
	}
	s.mu.Lock()
	r := s.runners[id]
	s.mu.Unlock()
	sent, err := r.client.Auth().SendCode(ctx, phone, auth.SendCodeOptions{})
	if err != nil {
		return State{}, fmt.Errorf("send authentication code failed")
	}
	switch v := sent.(type) {
	case *tg.AuthSentCode:
		r.mu.Lock()
		r.phone, r.codeHash = phone, v.PhoneCodeHash
		r.state.Status, r.state.QRURL, r.state.Error = "code_required", "", ""
		r.mu.Unlock()
	case *tg.AuthSentCodeSuccess:
		authorization, ok := v.Authorization.(*tg.AuthAuthorization)
		if !ok {
			return State{}, fmt.Errorf("unexpected authorization response")
		}
		user, _ := authorization.User.AsNotEmpty()
		r.setAuthorized(user)
	default:
		return State{}, fmt.Errorf("unexpected send-code response")
	}
	return r.snapshot(), nil
}

func (s *Service) SubmitCode(ctx context.Context, id, code string) (State, error) {
	s.mu.Lock()
	r := s.runners[id]
	s.mu.Unlock()
	if r == nil {
		return State{}, fmt.Errorf("account not started")
	}
	r.mu.RLock()
	phone, codeHash := r.phone, r.codeHash
	r.mu.RUnlock()
	if phone == "" || codeHash == "" {
		return State{}, fmt.Errorf("request an authentication code first")
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return State{}, fmt.Errorf("authentication code is required")
	}
	authorization, err := r.client.Auth().SignIn(ctx, phone, code, codeHash)
	if errors.Is(err, auth.ErrPasswordAuthNeeded) {
		r.mu.Lock()
		r.phone, r.codeHash = "", ""
		r.state.Status, r.state.Error = "password_required", ""
		r.mu.Unlock()
		return r.snapshot(), nil
	}
	if err != nil {
		return State{}, fmt.Errorf("code authentication failed")
	}
	r.mu.Lock()
	r.phone, r.codeHash = "", ""
	r.mu.Unlock()
	user, _ := authorization.User.AsNotEmpty()
	r.setAuthorized(user)
	return r.snapshot(), nil
}

func validPhone(phone string) bool {
	if len(phone) < 9 || len(phone) > 17 || phone[0] != '+' {
		return false
	}
	for _, r := range phone[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (s *Service) SubmitPassword(ctx context.Context, id, password string) (State, error) {
	s.mu.Lock()
	r := s.runners[id]
	s.mu.Unlock()
	if r == nil {
		return State{}, fmt.Errorf("account not started")
	}
	auth, err := r.client.Auth().Password(ctx, password)
	if err != nil {
		return State{}, fmt.Errorf("password authentication failed")
	}
	user, _ := auth.User.AsNotEmpty()
	r.setAuthorized(user)
	return r.snapshot(), nil
}

func (s *Service) Logout(ctx context.Context, id string) error {
	s.mu.Lock()
	r := s.runners[id]
	delete(s.runners, id)
	s.mu.Unlock()
	if r != nil {
		if r.raw != nil {
			_, _ = r.raw.AuthLogOut(ctx)
		}
		if r.cancel != nil {
			r.cancel()
		}
	}
	return os.RemoveAll(filepath.Join(s.dataDir, "sessions", id+".session"))
}

func (s *Service) SyncChats(ctx context.Context, id string) (int, error) {
	r, err := s.authorized(id)
	if err != nil {
		return 0, err
	}
	r.setState(func(st *State) { st.Syncing = true; st.Scanned = 0; st.Error = "" })
	defer r.setState(func(st *State) { st.Syncing = false })
	all := []catalog.Chat{}
	for _, folder := range []struct {
		id       int
		archived bool
	}{{0, false}, {1, true}} {
		builder := tgquery.NewQuery(r.raw).Dialogs().GetDialogs().FolderID(folder.id).BatchSize(100)
		iter := builder.Iter()
		for iter.Next(ctx) {
			if c, ok := chatFromDialog(id, folder.archived, iter.Value()); ok {
				all = append(all, c)
				r.setState(func(st *State) { st.Scanned++ })
			}
		}
		if err := iter.Err(); err != nil {
			return 0, err
		}
	}
	if err := s.catalog.UpsertChats(ctx, all); err != nil {
		return 0, err
	}
	return len(all), nil
}

func (s *Service) authorized(id string) (*runner, error) {
	s.mu.Lock()
	r := s.runners[id]
	s.mu.Unlock()
	if r == nil {
		return nil, fmt.Errorf("account not started")
	}
	if r.snapshot().Status != "authorized" {
		return nil, fmt.Errorf("account is not authorized")
	}
	return r, nil
}

func (s *Service) SyncMedia(ctx context.Context, accountID string, chatID int64) (int, error) {
	r, err := s.authorized(accountID)
	if err != nil {
		return 0, err
	}
	chat, err := s.catalog.GetChat(ctx, accountID, chatID)
	if err != nil {
		return 0, err
	}
	if chat.Forum {
		if err := s.syncTopics(ctx, r, chat); err != nil {
			return 0, err
		}
	}
	cursor, err := s.catalog.ScanCursor(ctx, accountID, chatID)
	if err != nil {
		return 0, err
	}
	peer := inputPeer(chat.ID, chat.Kind, chat.AccessHash)
	iter := tgquery.NewQuery(r.raw).Messages().GetHistory(peer).BatchSize(100).Iter()
	items := make([]catalog.Media, 0, 100)
	conversation := make([]catalog.Message, 0, 100)
	maxID := cursor
	count := 0
	for iter.Next(ctx) {
		elem := iter.Value()
		id := int64(elem.Msg.GetID())
		if cursor > 0 && id <= cursor {
			break
		}
		if id > maxID {
			maxID = id
		}
		if message, ok := messageFromMessage(accountID, chatID, elem); ok {
			conversation = append(conversation, message)
			if len(conversation) >= 100 {
				if err := s.catalog.UpsertMessages(ctx, conversation); err != nil {
					return 0, err
				}
				conversation = conversation[:0]
			}
		}
		if media, ok := mediaFromMessage(accountID, chatID, elem); ok {
			items = append(items, media)
			count++
			if len(items) >= 100 {
				if err := s.catalog.UpsertMedia(ctx, items); err != nil {
					return 0, err
				}
				items = items[:0]
			}
		}
	}
	if err := iter.Err(); err != nil {
		return 0, err
	}
	if len(items) > 0 {
		if err := s.catalog.UpsertMedia(ctx, items); err != nil {
			return 0, err
		}
	}
	if len(conversation) > 0 {
		if err := s.catalog.UpsertMessages(ctx, conversation); err != nil {
			return 0, err
		}
	}
	if err := s.catalog.UpdateScanCursor(ctx, accountID, chatID, maxID); err != nil {
		return 0, err
	}
	return count, nil
}

func (s *Service) syncTopics(ctx context.Context, r *runner, chat catalog.Chat) error {
	request := &tg.MessagesGetForumTopicsRequest{Peer: inputPeer(chat.ID, chat.Kind, chat.AccessHash), Limit: 100}
	seen := 0
	for {
		result, err := r.raw.MessagesGetForumTopics(ctx, request)
		if err != nil {
			return err
		}
		items := make([]catalog.Topic, 0, len(result.Topics))
		var last *tg.ForumTopic
		for _, item := range result.Topics {
			topic, ok := item.(*tg.ForumTopic)
			if !ok {
				continue
			}
			last = topic
			items = append(items, catalog.Topic{AccountID: chat.AccountID, ChatID: chat.ID, ID: int64(topic.ID), Title: topic.Title, Closed: topic.Closed, Pinned: topic.Pinned, UnreadCount: topic.UnreadCount})
		}
		if err := s.catalog.UpsertTopics(ctx, items); err != nil {
			return err
		}
		seen += len(result.Topics)
		if len(result.Topics) == 0 || seen >= result.Count || last == nil {
			return nil
		}
		request.OffsetTopic = last.ID
		request.OffsetID = last.TopMessage
		request.OffsetDate = last.Date
		if !result.OrderByCreateDate {
			for _, message := range result.Messages {
				if message.GetID() != last.TopMessage {
					continue
				}
				switch msg := message.(type) {
				case *tg.Message:
					request.OffsetDate = msg.Date
				case *tg.MessageService:
					request.OffsetDate = msg.Date
				}
				break
			}
		}
	}
}

func (s *Service) Resolve(ctx context.Context, task queue.Task) (downloader.Source, error) {
	r, err := s.authorized(task.AccountID)
	if err != nil {
		return nil, err
	}
	media, err := s.catalog.GetMedia(ctx, task.AccountID, task.ChatID, task.MessageID)
	if err != nil {
		return nil, err
	}
	fresh, err := s.refreshMedia(ctx, r, media)
	if err != nil {
		return nil, err
	}
	return &telegramSource{ctx: ctx, service: s, runner: r, media: fresh}, nil
}

func (s *Service) OpenMedia(ctx context.Context, accountID string, chatID, messageID int64, thumbnail bool) (io.ReadSeeker, string, string, error) {
	r, err := s.authorized(accountID)
	if err != nil {
		return nil, "", "", err
	}
	media, err := s.catalog.GetMedia(ctx, accountID, chatID, messageID)
	if err != nil {
		return nil, "", "", err
	}
	fresh := media
	original := media
	name, contentType := media.FileName, media.MIMEType
	previewUsed := false
	var inline []byte
	if thumbnail {
		resolved, preview, cached, previewErr := s.thumbnailMedia(ctx, r, media)
		if previewErr != nil {
			return nil, "", "", previewErr
		}
		original = resolved
		fresh = preview
		inline = cached
		name, contentType = preview.FileName, preview.MIMEType
		previewUsed = true
	} else {
		fresh, err = s.refreshMedia(ctx, r, media)
		if err != nil {
			return nil, "", "", err
		}
		original = fresh
	}
	source := &telegramSource{ctx: ctx, service: s, runner: r, media: fresh, original: original, thumbnail: previewUsed, inline: inline}
	return io.NewSectionReader(source, 0, source.Size()), name, contentType, nil
}

func (s *Service) ResolveRemoteMedia(ctx context.Context, accountID string, dialogID, messageID int64) (catalog.Media, error) {
	if dialogID == 0 || messageID <= 0 {
		return catalog.Media{}, fmt.Errorf("invalid remote media reference")
	}
	chatID := dialogID
	if chatID < 0 {
		chatID = -chatID
	}
	chat, err := s.catalog.GetChat(ctx, accountID, chatID)
	if err != nil {
		return catalog.Media{}, fmt.Errorf("NAS account has not indexed this conversation: %w", err)
	}
	if (chat.Kind == "user") != (dialogID > 0) {
		return catalog.Media{}, fmt.Errorf("conversation identity does not match the NAS catalog")
	}
	r, err := s.authorized(accountID)
	if err != nil {
		return catalog.Media{}, err
	}
	input := []tg.InputMessageClass{&tg.InputMessageID{ID: int(messageID)}}
	var result tg.MessagesMessagesClass
	if chat.Kind == "channel" || (chat.Kind == "group" && chat.AccessHash != 0) {
		result, err = r.raw.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{Channel: &tg.InputChannel{ChannelID: chat.ID, AccessHash: chat.AccessHash}, ID: input})
	} else {
		result, err = r.raw.MessagesGetMessages(ctx, input)
	}
	if err != nil {
		return catalog.Media{}, err
	}
	modified, ok := result.AsModified()
	if !ok || len(modified.GetMessages()) == 0 {
		return catalog.Media{}, fmt.Errorf("source message no longer exists")
	}
	message, ok := modified.GetMessages()[0].AsNotEmpty()
	if !ok {
		return catalog.Media{}, fmt.Errorf("source message is empty")
	}
	msg, ok := message.(*tg.Message)
	if !ok {
		return catalog.Media{}, fmt.Errorf("source message has no media")
	}
	if msg.Noforwards || msg.TTLPeriod > 0 || remoteResultProtected(modified.GetChats()) {
		return catalog.Media{}, remote.ErrProtectedContent
	}
	media, ok := mediaFromMessage(accountID, chat.ID, messages.Elem{Msg: msg})
	if !ok {
		return catalog.Media{}, fmt.Errorf("source media no longer exists")
	}
	if err := s.catalog.UpsertMedia(ctx, []catalog.Media{media}); err != nil {
		return catalog.Media{}, err
	}
	return media, nil
}

func remoteResultProtected(chats []tg.ChatClass) bool {
	for _, entity := range chats {
		switch chat := entity.(type) {
		case *tg.Channel:
			if chat.Noforwards {
				return true
			}
		case *tg.Chat:
			if chat.Noforwards {
				return true
			}
		}
	}
	return false
}

func (s *Service) thumbnailMedia(ctx context.Context, r *runner, media catalog.Media) (catalog.Media, catalog.Media, []byte, error) {
	chat, err := s.catalog.GetChat(ctx, media.AccountID, media.ChatID)
	if err != nil {
		return catalog.Media{}, catalog.Media{}, nil, err
	}
	input := []tg.InputMessageClass{&tg.InputMessageID{ID: int(media.MessageID)}}
	var result tg.MessagesMessagesClass
	if chat.Kind == "channel" || (chat.Kind == "group" && chat.AccessHash != 0) {
		result, err = r.raw.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{Channel: &tg.InputChannel{ChannelID: chat.ID, AccessHash: chat.AccessHash}, ID: input})
	} else {
		result, err = r.raw.MessagesGetMessages(ctx, input)
	}
	if err != nil {
		return catalog.Media{}, catalog.Media{}, nil, err
	}
	modified, ok := result.AsModified()
	if !ok || len(modified.GetMessages()) == 0 {
		return catalog.Media{}, catalog.Media{}, nil, fmt.Errorf("source message no longer exists")
	}
	message, ok := modified.GetMessages()[0].AsNotEmpty()
	if !ok {
		return catalog.Media{}, catalog.Media{}, nil, fmt.Errorf("source message is empty")
	}
	msg, ok := message.(*tg.Message)
	if !ok {
		return catalog.Media{}, catalog.Media{}, nil, fmt.Errorf("source message has no media")
	}
	fresh, ok := mediaFromMessage(media.AccountID, media.ChatID, messages.Elem{Msg: msg})
	if !ok {
		return catalog.Media{}, catalog.Media{}, nil, fmt.Errorf("source media no longer exists")
	}
	if fresh.Size != media.Size || fresh.FileID != media.FileID {
		return catalog.Media{}, catalog.Media{}, nil, fmt.Errorf("source media changed")
	}
	fresh.Selected, fresh.Downloaded = media.Selected, media.Downloaded
	if err := s.catalog.UpsertMedia(ctx, []catalog.Media{fresh}); err != nil {
		return catalog.Media{}, catalog.Media{}, nil, err
	}
	preview := fresh
	preview.MIMEType = "image/jpeg"
	preview.FileName = strings.TrimSuffix(media.FileName, filepath.Ext(media.FileName)) + "-preview.jpg"
	switch attached := msg.Media.(type) {
	case *tg.MessageMediaPhoto:
		photo, ok := attached.Photo.AsNotEmpty()
		if !ok {
			return catalog.Media{}, catalog.Media{}, nil, fmt.Errorf("photo preview is unavailable")
		}
		typeName, size, cached, ok := chooseThumbnail(photo.Sizes)
		if !ok {
			return catalog.Media{}, catalog.Media{}, nil, fmt.Errorf("photo preview is unavailable")
		}
		preview.LocationType, preview.FileID, preview.AccessHash, preview.FileReference, preview.ThumbSize, preview.DCID, preview.Size = "photo", photo.ID, photo.AccessHash, append([]byte(nil), photo.FileReference...), typeName, photo.DCID, size
		return fresh, preview, cached, nil
	case *tg.MessageMediaDocument:
		document, ok := attached.Document.AsNotEmpty()
		if !ok {
			return catalog.Media{}, catalog.Media{}, nil, fmt.Errorf("video preview is unavailable")
		}
		typeName, size, cached, ok := chooseThumbnail(document.Thumbs)
		if !ok {
			return catalog.Media{}, catalog.Media{}, nil, fmt.Errorf("video preview is unavailable")
		}
		preview.LocationType, preview.FileID, preview.AccessHash, preview.FileReference, preview.ThumbSize, preview.DCID, preview.Size = "document", document.ID, document.AccessHash, append([]byte(nil), document.FileReference...), typeName, document.DCID, size
		return fresh, preview, cached, nil
	default:
		return catalog.Media{}, catalog.Media{}, nil, fmt.Errorf("media preview is unavailable")
	}
}

func chooseThumbnail(sizes []tg.PhotoSizeClass) (string, int64, []byte, bool) {
	type candidate struct {
		typeName string
		width    int
		size     int64
		cached   []byte
	}
	var candidates []candidate
	for _, item := range sizes {
		switch size := item.(type) {
		case *tg.PhotoSize:
			candidates = append(candidates, candidate{size.Type, size.W, int64(size.Size), nil})
		case *tg.PhotoCachedSize:
			candidates = append(candidates, candidate{size.Type, size.W, int64(len(size.Bytes)), append([]byte(nil), size.Bytes...)})
		case *tg.PhotoSizeProgressive:
			if len(size.Sizes) > 0 {
				candidates = append(candidates, candidate{size.Type, size.W, int64(size.Sizes[len(size.Sizes)-1]), nil})
			}
		}
	}
	if len(candidates) == 0 {
		return "", 0, nil, false
	}
	best := candidates[0]
	for _, item := range candidates[1:] {
		if (best.width < 320 && item.width > best.width) || (best.width >= 320 && item.width >= 320 && item.width < best.width) {
			best = item
		}
	}
	return best.typeName, best.size, best.cached, best.size > 0
}

type telegramSource struct {
	ctx       context.Context
	service   *Service
	runner    *runner
	mu        sync.Mutex
	media     catalog.Media
	original  catalog.Media
	thumbnail bool
	inline    []byte
}

func (s *telegramSource) Size() int64 { return s.media.Size }
func (s *telegramSource) ReadAt(p []byte, offset int64) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if offset < 0 {
		return 0, fmt.Errorf("invalid media read offset")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.read(p, offset)
	if err != nil && (tgerr.Is(err, "FILE_REFERENCE_EXPIRED") || tgerr.Is(err, "FILE_REFERENCE_INVALID")) {
		if s.thumbnail {
			original, fresh, inline, refreshErr := s.service.thumbnailMedia(s.ctx, s.runner, s.original)
			if refreshErr != nil {
				return 0, refreshErr
			}
			s.original, s.media, s.inline = original, fresh, inline
		} else {
			fresh, refreshErr := s.service.refreshMedia(s.ctx, s.runner, s.media)
			if refreshErr != nil {
				return 0, refreshErr
			}
			s.media = fresh
		}
		return s.read(p, offset)
	}
	return n, err
}
func (s *telegramSource) read(p []byte, offset int64) (int, error) {
	if s.inline != nil {
		if offset >= int64(len(s.inline)) {
			return 0, io.EOF
		}
		n := copy(p, s.inline[offset:])
		if offset+int64(n) >= int64(len(s.inline)) {
			return n, io.EOF
		}
		return n, nil
	}
	total := 0
	for total < len(p) {
		current := offset + int64(total)
		if current >= s.media.Size {
			return total, io.EOF
		}
		requestOffset, requestLimit, prefix := telegramReadWindow(current, len(p)-total)
		var result tg.UploadFileClass
		for {
			var err error
			result, err = s.runner.raw.UploadGetFile(s.ctx, &tg.UploadGetFileRequest{Precise: true, Location: mediaLocation(s.media), Offset: requestOffset, Limit: requestLimit})
			if err == nil {
				break
			}
			waited, waitErr := tgerr.FloodWait(s.ctx, err)
			if waited {
				continue
			}
			return total, waitErr
		}
		file, ok := result.(*tg.UploadFile)
		if !ok {
			return total, fmt.Errorf("unexpected download response %T", result)
		}
		if prefix >= len(file.Bytes) {
			return total, io.EOF
		}
		n := copy(p[total:], file.Bytes[prefix:])
		total += n
		if total == len(p) {
			return total, nil
		}
		if n == 0 || len(file.Bytes) < requestLimit || current+int64(n) >= s.media.Size {
			return total, io.EOF
		}
	}
	return total, nil
}

func telegramReadWindow(offset int64, length int) (requestOffset int64, requestLimit, prefix int) {
	const alignment = 1024
	const maximum = 1 << 20
	requestOffset = offset - offset%alignment
	prefix = int(offset - requestOffset)
	requestLimit = prefix + length
	requestLimit = (requestLimit + alignment - 1) / alignment * alignment
	if requestLimit < alignment {
		requestLimit = alignment
	}
	if requestLimit > maximum {
		requestLimit = maximum
	}
	return requestOffset, requestLimit, prefix
}
func mediaLocation(m catalog.Media) tg.InputFileLocationClass {
	if m.LocationType == "photo" {
		return &tg.InputPhotoFileLocation{ID: m.FileID, AccessHash: m.AccessHash, FileReference: m.FileReference, ThumbSize: m.ThumbSize}
	}
	return &tg.InputDocumentFileLocation{ID: m.FileID, AccessHash: m.AccessHash, FileReference: m.FileReference, ThumbSize: m.ThumbSize}
}

func (s *Service) refreshMedia(ctx context.Context, r *runner, old catalog.Media) (catalog.Media, error) {
	chat, err := s.catalog.GetChat(ctx, old.AccountID, old.ChatID)
	if err != nil {
		return catalog.Media{}, err
	}
	input := []tg.InputMessageClass{&tg.InputMessageID{ID: int(old.MessageID)}}
	var result tg.MessagesMessagesClass
	if chat.Kind == "channel" || (chat.Kind == "group" && chat.AccessHash != 0) {
		result, err = r.raw.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{Channel: &tg.InputChannel{ChannelID: chat.ID, AccessHash: chat.AccessHash}, ID: input})
	} else {
		result, err = r.raw.MessagesGetMessages(ctx, input)
	}
	if err != nil {
		return catalog.Media{}, err
	}
	modified, ok := result.AsModified()
	if !ok || len(modified.GetMessages()) == 0 {
		return catalog.Media{}, fmt.Errorf("source message no longer exists")
	}
	msg, ok := modified.GetMessages()[0].AsNotEmpty()
	if !ok {
		return catalog.Media{}, fmt.Errorf("source message is empty")
	}
	fresh, ok := mediaFromMessage(old.AccountID, old.ChatID, messages.Elem{Msg: msg})
	if !ok {
		return catalog.Media{}, fmt.Errorf("source media no longer exists")
	}
	if fresh.Size != old.Size || fresh.FileID != old.FileID {
		return catalog.Media{}, fmt.Errorf("source media changed")
	}
	fresh.Selected = old.Selected
	fresh.Downloaded = old.Downloaded
	if err := s.catalog.UpsertMedia(ctx, []catalog.Media{fresh}); err != nil {
		return catalog.Media{}, err
	}
	return fresh, nil
}

func sanitizeError(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	if len(text) > 240 {
		text = text[:240]
	}
	return text
}
