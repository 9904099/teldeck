package tgclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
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
	ctx                 context.Context
	accounts            *account.Store
	catalog             *catalog.Store
	dataDir             string
	mu                  sync.Mutex
	runners             map[string]*runner
	appMu               sync.Mutex // lock order: application lifecycle -> runners -> runner state
	proxy               proxySettings
	proxyErr            error
	resumeAccounts      map[string]bool
	startupPending      map[string]bool
	invalidateDownloads func(context.Context, string) error
	routeRestorer       func(context.Context, []string) error
	proxyProbes         map[string]ProxyProbe
	// probeTargets overrides the Telegram DC endpoints used by proxy tests.
	probeTargets []string
	generation   uint64
	// attempt is an internal transport fault-injection seam; nil uses gotd.
	attempt func(*runner) error
}

type runner struct {
	credentials     account.Credentials
	client          *telegram.Client
	raw             *tg.Client
	runCtx          context.Context
	cancel          context.CancelFunc
	clientCtx       context.Context
	done            chan struct{}
	loggedIn        qrlogin.LoggedIn
	ready           chan struct{}
	readyOnce       sync.Once
	mu              sync.RWMutex
	state           State
	qrRunning       bool
	proxyHealth     proxyHealth
	phone           string
	codeHash        string
	attempt         func(*runner) error
	generation      uint64
	events          chan string
	supervisedDone  chan struct{}
	replaced        chan struct{}
	suppressDone    chan struct{}
	suppressed      atomic.Bool
	terminalFailure atomic.Uint32
	exitReason      string
	retryDelay      time.Duration
	retryAfter      time.Time
	dlMu            sync.Mutex
	dlPools         map[int]*dcPoolEntry
	dlCreating      map[int]chan struct{}
	dlRetiredUntil  map[int]time.Time
}

func NewService(ctx context.Context, accounts *account.Store, catalogStore *catalog.Store, dataDir string) *Service {
	s := &Service{ctx: ctx, accounts: accounts, catalog: catalogStore, dataDir: dataDir, runners: map[string]*runner{}}
	s.proxyErr = s.initApplicationProxy()
	s.startupPending = map[string]bool{}
	if restored, err := accounts.List(); err == nil {
		for _, a := range restored {
			s.startupPending[a.ID] = true
		}
	}
	return s
}

func (s *Service) Accounts() ([]account.Public, error) { return s.accounts.List() }
func (s *Service) SaveAccount(c account.Credentials) error {
	if err := c.ApplyDefaults(); err != nil {
		return err
	}
	unlock := s.lockAccount(c.ID)
	defer unlock()
	var oldAPIID int
	var oldAPIHash string
	if old, err := s.accounts.Load(c.ID); err == nil {
		oldAPIID, oldAPIHash = old.APIID, old.APIHash
		c.Proxies, c.ActiveProxyID, c.ProxyURL = old.Proxies, old.ActiveProxyID, old.ProxyURL
		c.Disconnected = old.Disconnected
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else {
		// Account proxy input is retired; existing legacy fields are preserved only.
		c.ProxyURL, c.ActiveProxyID, c.Proxies, c.Disconnected = "", "", nil, false
	}
	if err := s.accounts.Save(c); err != nil {
		return err
	}
	if oldAPIID != 0 && (oldAPIID != c.APIID || oldAPIHash != c.APIHash) {
		stopCtx, cancel := context.WithTimeout(s.ctx, 3*time.Second)
		_ = s.stopRunner(stopCtx, c.ID)
		cancel()
	}
	return nil
}

// UpdateProxy is retired: old clients must not mutate global policy.
func (s *Service) UpdateProxy(id, proxyURL string) (account.Public, error) {
	return account.Public{}, fmt.Errorf("account proxy API retired; use application proxies")
}

func (s *Service) Start(ctx context.Context, id string) (State, error) {
	if err := ctx.Err(); err != nil {
		return State{}, err
	}
	unlock := s.lockAccount(id)
	if err := ctx.Err(); err != nil {
		unlock()
		return State{}, err
	}
	r, err := s.startRunner(id)
	unlock()
	if err != nil {
		return State{}, err
	}
	select {
	case <-ctx.Done():
		return State{}, ctx.Err()
	case <-r.ready:
		return r.snapshot(), nil
	}
}

// Caller holds the per-account lifecycle lock.
func (s *Service) startRunner(id string) (*runner, error) {
	// Caller owns appMu; even a permanent startup failure ends startup waiting.
	defer delete(s.startupPending, id)
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	credentials, err := s.accounts.Load(id)
	if err != nil {
		return nil, err
	}
	if s.proxyBlocked() {
		// Start already validated the request context and account. Preserve its
		// intent while the app route is disabled, including startup after reboot.
		if s.proxyErr == nil {
			if s.resumeAccounts == nil {
				s.resumeAccounts = map[string]bool{}
			}
			s.resumeAccounts[id] = true
		}
		return nil, fmt.Errorf("应用出站已禁用或需迁移，请在应用代理设置选择连接")
	}
	s.mu.Lock()
	r := s.runners[id]
	if r != nil && (r.suppressed.Load() || r.terminal() || (r.exited() && time.Now().Before(r.retryAfter))) {
		s.mu.Unlock()
		return r, nil
	}
	if r == nil || r.exited() {
		credentials.ProxyURL = s.applicationProxyURL()
		credentials.ActiveProxyID = s.proxy.ActiveProxyID
		credentials.Disconnected = false
		created, err := s.newRunner(credentials)
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		created.retryDelay = retryDelay(0)
		if r != nil {
			created.retryDelay = retryDelay(r.retryDelay)
		}
		s.generation++
		created.generation = s.generation
		if r != nil && r.replaced != nil {
			close(r.replaced)
		}
		r = created
		s.runners[id] = r
		go r.run()
		go s.supervise(id, r)
	}
	s.mu.Unlock()
	return r, nil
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
	r := &runner{replaced: make(chan struct{}), events: make(chan string, 1), supervisedDone: make(chan struct{}), suppressDone: make(chan struct{}), attempt: s.attempt, credentials: credentials, loggedIn: loggedIn, ready: make(chan struct{}), state: State{AccountID: credentials.ID, Status: "connecting"}}
	r.clientCtx, r.cancel = context.WithCancel(s.ctx)
	r.done = make(chan struct{})
	r.client = telegram.NewClient(credentials.APIID, credentials.APIHash, telegram.Options{
		OnDead:         r.onDead,
		SessionStorage: &session.FileStorage{Path: sessionPath},
		UpdateHandler:  dispatcher,
		Resolver:       dcs.Plain(dcs.PlainOptions{Dial: dcs.DialFunc(dial)}),
		Device: telegram.DeviceConfig{
			DeviceModel:    "Teldeck (" + runtime.GOOS + ")",
			SystemVersion:  runtime.GOOS + "/" + runtime.GOARCH,
			AppVersion:     "2.1.3",
			SystemLangCode: "zh",
			LangCode:       "zh",
		},
	})
	return r, nil
}

func (r *runner) run() {
	defer close(r.done)
	defer r.cancel()
	attempt := r.attempt
	if attempt == nil {
		attempt = (*runner).runTelegram
	}
	started := time.Now()
	err := attempt(r)
	reason := connectionReason(err)
	if r.clientCtx.Err() != nil {
		reason = "lifecycle_cancellation"
	}
	r.exitReason = reason
	if reason == "authorization_invalid" {
		r.terminalFailure.Store(1)
	}
	if reason == "key_fingerprint_invalid" {
		r.terminalFailure.Store(2)
	}
	r.setState(func(s *State) {
		s.Error = reason
		s.Status = "reconnecting"
		s.QRURL = ""
		s.QRExpires = time.Time{}
		if r.clientCtx.Err() != nil {
			s.Status = "stopped"
			s.Error = "lifecycle_cancellation"
		}
		if reason == "authorization_invalid" {
			s.Status = "auth_required"
		}
		if reason == "key_fingerprint_invalid" {
			s.Status = "configuration_error"
		}
	})
	if time.Since(started) >= time.Minute {
		r.retryDelay = time.Second
	}
	r.retryAfter = time.Now().Add(r.retryDelay)
	r.readyOnce.Do(func() { close(r.ready) })
}

func (r *runner) runTelegram() error {
	return r.client.Run(r.clientCtx, func(runCtx context.Context) error {
		r.mu.Lock()
		r.runCtx = runCtx
		r.raw = r.client.API()
		r.mu.Unlock()
		status, err := r.client.Auth().Status(runCtx)
		if err != nil {
			return err
		}
		if status.Authorized {
			r.setAuthorized(status.User)
		} else {
			r.setState(func(s *State) { s.Status = "awaiting_qr"; s.Error = "" })
		}
		r.readyOnce.Do(func() { close(r.ready) })
		<-runCtx.Done()
		r.closeDownloadPool()
		return runCtx.Err()
	})
}

// Only Run completion permits a new session owner. Internal reconnects and
// canceled-but-still-stopping runners must keep their existing owner.
func (r *runner) exited() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

func (r *runner) setState(change func(*State)) { r.mu.Lock(); defer r.mu.Unlock(); change(&r.state) }
func (r *runner) snapshot() State {
	r.mu.RLock()
	defer r.mu.RUnlock()
	state := r.state
	switch r.terminalFailure.Load() {
	case 1:
		state.Status = "auth_required"
		state.Error = "authorization_invalid"
	case 2:
		state.Status = "configuration_error"
		state.Error = "key_fingerprint_invalid"
	}
	if r.terminal() {
		state.QRURL = ""
		state.QRExpires = time.Time{}
	}
	return state
}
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
	unlock := s.lockAccount(id)
	defer unlock()
	if s.proxyBlocked() {
		return State{AccountID: id, Status: "disconnected"}
	}
	s.mu.Lock()
	r := s.runners[id]
	s.mu.Unlock()
	if r == nil {
		return State{AccountID: id, Status: "stopped"}
	}
	return r.snapshot()
}

// startLoginRunner retains the exact owner whose readiness was observed. Never
// look up a new owner after Start: logout may remove it and supervision may
// install an unready generation. No lifecycle lock is held across a wait/RPC.
func (s *Service) startLoginRunner(ctx context.Context, id string) (*runner, context.Context, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	s.appMu.Lock()
	if err := ctx.Err(); err != nil {
		s.appMu.Unlock()
		return nil, nil, err
	}
	if _, loadErr := s.accounts.Load(id); errors.Is(loadErr, os.ErrNotExist) {
		_ = s.accounts.Save(account.Credentials{ID: id})
	}
	r, err := s.startRunner(id)
	s.appMu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	select {
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case <-s.ctx.Done():
		return nil, nil, s.ctx.Err()
	case <-r.suppressDone:
		return nil, nil, fmt.Errorf("account connection changed")
	case <-r.ready:
	}
	s.appMu.Lock()
	defer s.appMu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	s.mu.Lock()
	current := s.runners[id]
	s.mu.Unlock()
	r.mu.RLock()
	runCtx := r.runCtx
	r.mu.RUnlock()
	if s.ctx.Err() != nil || s.proxyBlocked() || current != r || r.suppressed.Load() || r.terminal() || r.exited() || runCtx == nil || runCtx.Err() != nil {
		return nil, nil, fmt.Errorf("account connection changed")
	}
	return r, runCtx, nil
}

func (s *Service) StartQR(ctx context.Context, id string) (State, error) {
	r, runCtx, err := s.startLoginRunner(ctx, id)
	if err != nil {
		return State{}, err
	}
	r.mu.Lock()
	if r.qrRunning {
		state := r.state
		r.mu.Unlock()
		return state, nil
	}
	r.qrRunning = true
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
	r, runCtx, err := s.startLoginRunner(ctx, id)
	if err != nil {
		return State{}, err
	}
	// Either request cancellation or owner shutdown cancels this RPC, without
	// giving the request ownership of the live Run.
	requestCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(runCtx, cancel)
	defer stop()
	defer cancel()
	sent, err := r.client.Auth().SendCode(requestCtx, phone, auth.SendCodeOptions{})
	if err != nil {
		return State{}, fmt.Errorf("send authentication code failed")
	}
	s.appMu.Lock()
	defer s.appMu.Unlock()
	s.mu.Lock()
	current := s.runners[id]
	s.mu.Unlock()
	if current != r || r.suppressed.Load() || r.terminal() || r.exited() || runCtx.Err() != nil || ctx.Err() != nil {
		return State{}, fmt.Errorf("account connection changed")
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
	unlock := s.lockAccount(id)
	defer unlock()
	if err := s.withdrawDownloads(ctx, id); err != nil {
		return err
	}
	s.mu.Lock()
	r := s.runners[id]
	s.mu.Unlock()
	if r != nil {
		r.mu.RLock()
		raw := r.raw
		r.mu.RUnlock()
		if raw != nil {
			_, _ = raw.AuthLogOut(ctx)
		}
	}
	if err := s.stopRunner(ctx, id); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(s.dataDir, "sessions", id+".session")); err != nil {
		return err
	}
	delete(s.resumeAccounts, id)
	return nil
}

func (s *Service) SyncChats(ctx context.Context, id string) (int, error) {
	r, err := s.authorized(ctx, id)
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

func (s *Service) authorized(ctx context.Context, id string) (*runner, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Background callers must not introduce an unbounded per-call recovery wait.
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
	}
	var previous *runner
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.appMu.Lock()
		if err := ctx.Err(); err != nil {
			s.appMu.Unlock()
			return nil, err
		}
		if err := s.ctx.Err(); err != nil {
			s.appMu.Unlock()
			return nil, err
		}
		if s.proxyBlocked() {
			s.appMu.Unlock()
			return nil, fmt.Errorf("application outbound disabled")
		}
		s.mu.Lock()
		r := s.runners[id]
		s.mu.Unlock()
		if previous != nil && (previous.suppressed.Load() || (r != previous && !previous.exited())) {
			s.appMu.Unlock()
			return nil, fmt.Errorf("account connection changed")
		}
		if r == nil {
			pending := s.startupPending[id]
			s.appMu.Unlock()
			if pending {
				return nil, errDownloadAccountStarting
			}
			return nil, fmt.Errorf("account not started")
		}
		if r.suppressed.Load() || r.terminal() {
			s.appMu.Unlock()
			return nil, fmt.Errorf("account is not authorized")
		}
		if r.exited() {
			var err error
			r, err = s.startRunner(id)
			if err != nil {
				s.appMu.Unlock()
				return nil, err
			}
		}
		status := r.snapshot().Status
		var changed <-chan struct{}
		done := r.done
		switch {
		case r.terminal() || r.suppressed.Load():
			s.appMu.Unlock()
			return nil, fmt.Errorf("account is not authorized")
		case r.exited():
			changed = r.replaced
			done = nil // A closed exit channel must not busy-loop during backoff.
		case status == "connecting":
			changed = r.ready
		case status == "reconnecting":
			// Run publishes its exit state just before closing done.
			changed = r.done
		case status == "authorized":
			s.appMu.Unlock()
			return r, nil
		default:
			s.appMu.Unlock()
			return nil, fmt.Errorf("account is not authorized")
		}
		previous = r
		s.appMu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.ctx.Done():
			return nil, s.ctx.Err()
		case <-r.suppressDone:
			return nil, fmt.Errorf("account connection changed")
		case <-changed:
		case <-done:
		}
	}
}

func (s *Service) SyncMedia(ctx context.Context, accountID string, chatID int64) (int, error) {
	r, err := s.authorized(ctx, accountID)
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

func (s *Service) Resolve(ctx context.Context, task queue.Task) (source downloader.Source, err error) {
	var r *runner
	defer func() { err = classifyDownloadError(ctx, r, err) }()
	rpcCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	r, err = s.authorized(rpcCtx, task.AccountID)
	if err != nil {
		return nil, err
	}
	media, err := s.catalog.GetMedia(ctx, task.AccountID, task.ChatID, task.MessageID)
	if err != nil {
		return nil, err
	}
	fresh, err := s.refreshMedia(rpcCtx, r, media)
	if err != nil {
		return nil, err
	}
	return &telegramSource{ctx: ctx, service: s, runner: r, media: fresh}, nil
}

func (s *Service) OpenMedia(ctx context.Context, accountID string, chatID, messageID int64, thumbnail bool) (io.ReadSeeker, string, string, error) {
	r, err := s.authorized(ctx, accountID)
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
	r, err := s.authorized(ctx, accountID)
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
		return catalog.Media{}, catalog.Media{}, nil, queue.ErrSourceChanged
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
	// targetDC tracks the DC serving this file (initialized from media.DCID and
	// updated on FILE_MIGRATE). mainOnly pins this file to the primary client
	// only after a pool transport failure.
	targetDC atomic.Int32
	mainOnly atomic.Bool
}

func (s *telegramSource) Size() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.media.Size
}
func (s *telegramSource) Identity() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return fmt.Sprintf("%s:%d:%d", s.media.LocationType, s.media.FileID, s.media.Size)
}
func (s *telegramSource) snapshot() (catalog.Media, []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.media, s.inline
}

// ReadAt is safe for concurrent use: network reads run without holding the
// source lock, which only guards the file reference refresh.
func (s *telegramSource) ReadAt(p []byte, offset int64) (n int, err error) {
	defer func() {
		if !errors.Is(err, io.EOF) {
			err = classifyDownloadError(s.ctx, s.runner, err)
		}
	}()
	if len(p) == 0 {
		return 0, nil
	}
	if offset < 0 {
		return 0, fmt.Errorf("invalid media read offset")
	}
	media, inline := s.snapshot()
	n, err = s.read(media, inline, p, offset)
	if err != nil && (tgerr.Is(err, "FILE_REFERENCE_EXPIRED") || tgerr.Is(err, "FILE_REFERENCE_INVALID")) {
		media, inline, err = s.refresh(media)
		if err != nil {
			return 0, err
		}
		return s.read(media, inline, p, offset)
	}
	return n, err
}

// refresh renews the file reference once for all concurrent readers that
// observed the same expired reference.
func (s *telegramSource) refresh(stale catalog.Media) (catalog.Media, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !bytes.Equal(s.media.FileReference, stale.FileReference) {
		return s.media, s.inline, nil
	}
	if s.thumbnail {
		original, fresh, inline, refreshErr := s.service.thumbnailMedia(s.ctx, s.runner, s.original)
		if refreshErr != nil {
			return catalog.Media{}, nil, refreshErr
		}
		s.original, s.media, s.inline = original, fresh, inline
	} else {
		fresh, refreshErr := s.service.refreshMedia(s.ctx, s.runner, s.media)
		if refreshErr != nil {
			return catalog.Media{}, nil, refreshErr
		}
		s.media = fresh
	}
	return s.media, s.inline, nil
}

func (s *telegramSource) getFile(media catalog.Media, offset int64, limit int) (tg.UploadFileClass, error) {
	if s.targetDC.Load() == 0 && media.DCID > 0 {
		s.targetDC.CompareAndSwap(0, int32(media.DCID))
	}
	for {
		var api *tg.Client
		dcID := int(s.targetDC.Load())
		pooled := false
		if !s.mainOnly.Load() {
			if api = s.runner.downloadAPIForDC(s.ctx, dcID); api != nil {
				pooled = true
			}
		}
		if api == nil {
			api = s.runner.raw
		}
		rpcCtx, cancel := context.WithTimeout(s.ctx, 45*time.Second)
		result, err := api.UploadGetFile(rpcCtx, &tg.UploadGetFileRequest{Precise: true, Location: mediaLocation(media), Offset: offset, Limit: limit})
		cancel()
		if err == nil || !pooled || s.ctx.Err() != nil {
			return result, err
		}
		if rpcErr, ok := tgerr.As(err); ok {
			if rpcErr.Type == "FILE_MIGRATE" {
				if rpcErr.Argument > 0 && rpcErr.Argument != dcID {
					s.targetDC.Store(int32(rpcErr.Argument))
					continue
				}
				s.mainOnly.Store(true)
				continue
			}
			return result, err
		}
		// Transport failure on the auxiliary DC pool: retire this DC's pool for a
		// while and retry this request on the primary connection, which owns recovery.
		s.runner.retireDownloadPool(dcID)
		s.mainOnly.Store(true)
	}
}
func (s *telegramSource) read(media catalog.Media, inline []byte, p []byte, offset int64) (int, error) {
	if inline != nil {
		if offset >= int64(len(inline)) {
			return 0, io.EOF
		}
		n := copy(p, inline[offset:])
		if offset+int64(n) >= int64(len(inline)) {
			return n, io.EOF
		}
		return n, nil
	}
	total := 0
	for total < len(p) {
		current := offset + int64(total)
		if current >= media.Size {
			return total, io.EOF
		}
		requestOffset, requestLimit, prefix := telegramReadWindow(current, len(p)-total)
		var result tg.UploadFileClass
		for {
			var err error
			result, err = s.getFile(media, requestOffset, requestLimit)
			if err == nil {
				break
			}
			waited, waitErr := tgerr.FloodWait(s.ctx, err)
			if waited {
				continue
			}
			return total, classifyDownloadError(s.ctx, s.runner, waitErr)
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
		if n == 0 || len(file.Bytes) < requestLimit || current+int64(n) >= media.Size {
			return total, io.EOF
		}
	}
	return total, nil
}

// telegramReadWindow maps an arbitrary byte range onto an upload.getFile
// request in precise mode: offset and limit are 1 KiB aligned, limit is at
// most 1 MiB and the request never crosses a 1 MiB boundary.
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
	if boundary := maximum - int(requestOffset%maximum); requestLimit > boundary {
		requestLimit = boundary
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
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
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
		return catalog.Media{}, queue.ErrSourceChanged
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
	return connectionReason(err)
}
