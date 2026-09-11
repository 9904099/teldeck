package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/9904099/teldeck/internal/queue"
)

func TestHealthAndEmptyQueueAreServedByEmbeddedApplication(t *testing.T) {
	store, err := queue.Open(filepath.Join(t.TempDir(), "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	h := New(store, Info{Version: "test"})

	r := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("health status = %d", w.Code)
	}
	var health map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &health); err != nil {
		t.Fatal(err)
	}
	if health["status"] != "ok" || health["version"] != "test" {
		t.Fatalf("health = %#v", health)
	}

	r = httptest.NewRequest(http.MethodGet, "/api/downloads", nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("downloads status=%d body=%q", w.Code, w.Body.String())
	}
}

func TestDashboardIsProductShellWithoutFabricatedTelegramData(t *testing.T) {
	store, err := queue.Open(filepath.Join(t.TempDir(), "state.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	New(store, Info{Version: "test"}).ServeHTTP(w, r)
	body := w.Body.String()
	for _, required := range []string{
		// 设计稿外壳：app-bar 全局搜索 + 左侧导航 + 工作区
		`class="app-bar"`, `class="nav"`, `class="workspace"`, `id="global-search"`,
		// 侧栏五个视图入口（data-go 驱动，选中态用 aria-current）
		`data-go="conversation"`, `data-go="media"`, `data-go="downloads"`, `data-go="devices"`, `data-go="settings"`,
		// 五个视图容器，同一时刻只有一个 .active
		`id="view-conversation"`, `id="view-media"`, `id="view-downloads"`, `id="view-devices"`, `id="view-settings"`,
		// 设置页：应用级代理不依赖任何账号
		`id="proxy-form"`, `id="proxy-status"`, `id="proxy-edit-url"`, "应用代理", "所有账号", "应用代理文件",
		"Teldeck", "已下载文件", "/api/downloads", "account-form", "chat-search", "conversation-tab", "conversation-timeline", "media-tab", "media-table", "select-matching", "queue-selected", "download-list", "change-download-directory", "download-directory-summary", "new-directory-name", "create-directory-here", "delete-directory-here", "directory-dialog", "download-file-list", "select-all-files", "invert-file-selection", "delete-selected-files", "media-preview", "preview-content", "qr-panel", "phone-form", "code-form", "topic-filter"} {
		if !strings.Contains(body, required) {
			t.Fatalf("dashboard missing %q", required)
		}
	}
	for _, forbidden := range []string{"示例频道", "demo media", "fake", "将在下一开发切片", "尚未接入", "proxy-account", `id="proxy-url"`, `name="proxy_url"`, "账号代理", "0600 账号文件"} {
		if strings.Contains(strings.ToLower(body), strings.ToLower(forbidden)) {
			t.Fatalf("dashboard contains fabricated marker %q", forbidden)
		}
	}
}

func TestDashboardSeparatesCompletedTasksFromActiveDownloadQueue(t *testing.T) {
	page, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	script, err := webFiles.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	content := string(page) + string(script)
	for _, marker := range []string{
		`id="download-completed-tab"`,
		`>完成队列<`,
		"task.status==='completed'",
		"task.status!=='completed'",
		"const visible=new Set(visibleDownloads().map(task=>task.id))",
	} {
		if !strings.Contains(content, marker) {
			t.Fatalf("completed download queue separation missing %q", marker)
		}
	}
}

func TestDashboardAvoidsUnchangedPollingAndCheckboxFullRenders(t *testing.T) {
	script, err := webFiles.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	body := string(script)
	for _, marker := range []string{
		"downloadSignature",
		"async function loadDownloads(force=false)",
		"if(!force&&signature===state.downloadSignature)",
		"if(document.hidden||globalPollBusy)return",
		"function reconcileRows(",
		"list.insertBefore(entry.node,at||null)",
		"renderDownloadSelectionSummary()",
		"updateDownloadProgress()",
		"download-progress-label",
		"download-progress-fill",
	} {
		if !strings.Contains(body, marker) {
			t.Fatalf("responsive dashboard contract missing %q", marker)
		}
	}
	if strings.Contains(body, "state.selectedDownloads.delete(t.id);renderDownloads()") {
		t.Fatal("download checkbox still rebuilds the complete task list")
	}
}

func TestDashboardManagesPairedDownloadTerminals(t *testing.T) {
	page, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	script, err := webFiles.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	content := string(page) + string(script)
	for _, marker := range []string{
		// 设计稿侧栏入口文案由“远程下载终端”收口为“远程设备”
		"远程设备", `data-go="devices"`, `id="view-devices"`,
		"create-device-pairing", "device-pairing-code", "device-list", "/api/device-pairings", "/api/devices", "服务器地址", "location.origin"} {
		if !strings.Contains(content, marker) {
			t.Fatalf("remote terminal management missing %q", marker)
		}
	}
}

func TestAsyncLoginFormsKeepFormReferenceAcrossAwait(t *testing.T) {
	script, err := webFiles.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	body := string(script)
	if strings.Contains(body, "e.currentTarget.reset()") {
		t.Fatal("async login handler reads event.currentTarget after await")
	}
	for _, formID := range []string{"phone-form", "code-form", "password-form"} {
		marker := "$('#" + formID + "').onsubmit=async e=>{e.preventDefault();const form=e.currentTarget;"
		if !strings.Contains(body, marker) {
			t.Fatalf("%s does not retain its form before awaiting", formID)
		}
	}
}

func TestSelectingChatAutomaticallyConnectsConversation(t *testing.T) {
	script, err := webFiles.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	page, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	body := string(script)
	html := string(page)
	if strings.Contains(html, `id="sync-media"`) || strings.Contains(html, ">同步对话<") {
		t.Fatal("conversation still requires a manual sync button")
	}
	for _, marker := range []string{
		"connectConversation(chat,selection)",
		"conversation-status",
		"/media/sync",
		"status==='syncing'",
		"loadConversation()",
		"status.status!=='syncing'||state.connectionStatus!=='connected'",
	} {
		if !strings.Contains(body+html, marker) {
			t.Fatalf("automatic conversation connection missing %q", marker)
		}
	}
	if strings.Contains(body, "请点击“同步对话”") {
		t.Fatal("empty state still instructs manual synchronization")
	}
}

func TestConversationResponsesCannotOverwriteNewlySelectedChat(t *testing.T) {
	script, err := webFiles.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	body := string(script)
	for _, marker := range []string{
		"selection:0",
		"state.selection++",
		"const selection=state.selection",
		"if(selection!==state.selection)return",
		"scheduleConversation(account,chatID,selection",
		"connectConversation({id:chatID},selection)",
		"client_id:conversationClient,selection:String(selection)",
		"state.connectionRetry=Math.min(state.connectionRetry+1,5)",
		"await loadVisibleConversation()",
		"if(!conversationVisible()||selection!==state.selection)return",
		"topicRequest:0,mediaRequest:0,messageRequest:0",
		"const request=++state.topicRequest",
		"const request=++state.mediaRequest",
		"const request=++state.messageRequest",
		"request!==state.messageRequest",
	} {
		if !strings.Contains(body, marker) {
			t.Fatalf("stale conversation response guard missing %q", marker)
		}
	}
}

func TestClosingMediaPreviewStopsPlaybackAndReleasesSource(t *testing.T) {
	script, err := webFiles.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	body := string(script)
	for _, marker := range []string{"function closeMediaPreview()", "video.pause()", "video.removeAttribute('src')", "video.load()", "oncancel=e=>{e.preventDefault();closeMediaPreview()"} {
		if !strings.Contains(body, marker) {
			t.Fatalf("media preview cleanup missing %q", marker)
		}
	}
}

func TestMediaSearchProvidesThumbnailColumnAndConversationPreviewNavigation(t *testing.T) {
	page, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	script, err := webFiles.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	content := string(page) + string(script)
	for _, marker := range []string{"<th>缩略图</th>", "preview-previous", "preview-next", "preview-context", "mediaThumbnail(m)", "message_ids", "min_size", "max_size", "date_from", "date_to"} {
		if !strings.Contains(content, marker) {
			t.Fatalf("media table selection/preview contract missing %q", marker)
		}
	}
	if strings.Contains(content, "Promise.all(items.map(m=>selectMedia(m,selected)))") {
		t.Fatal("current-page selection still emits one request per media item")
	}
}

func TestMediaTableHeadersExposeSortableColumnsWithKeyboardAccess(t *testing.T) {
	page, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	script, err := webFiles.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	content := string(page) + string(script)
	// 四个可排序列必须带 data-sort-key、键盘可达标记和 aria-sort 状态。
	for _, marker := range []string{
		`<th class="sortable" data-sort-key="name"`,
		`<th class="sortable" data-sort-key="type"`,
		`<th class="sortable num-col" data-sort-key="size"`,
		`<th class="sortable" data-sort-key="date"`,
		`role="button"`,
		`tabindex="0"`,
		`aria-sort="descending"`,
	} {
		if !strings.Contains(content, marker) {
			t.Fatalf("media sortable header contract missing %q", marker)
		}
	}
	// 缩略图列保持不可排序，避免破坏既有选择与预览列序。
	if strings.Contains(string(page), `data-sort-key="thumbnail"`) {
		t.Fatal("thumbnail column must stay non-sortable")
	}
	// 前端必须把排序状态送进查询串，并在换序后回到第一页。
	for _, marker := range []string{
		"sort:'date',sortDir:'desc'",
		"p.set('sort'",
		"p.set('dir'",
		"function applyMediaSort(key)",
		"function syncMediaSortHeaders()",
		"state.offset=0",
	} {
		if !strings.Contains(string(script), marker) {
			t.Fatalf("media sort request contract missing %q", marker)
		}
	}
	// 大小区间非法时要给出可见反馈，而不是静默返回空结果。
	for _, marker := range []string{"clearSizeFilterError()", "markSizeFilterError()", "classList.add('invalid')"} {
		if !strings.Contains(string(script), marker) {
			t.Fatalf("size filter validation contract missing %q", marker)
		}
	}
}

func TestDesktopLayoutUsesInternalScrollRegionsAndHumanSizeUnits(t *testing.T) {
	page, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	script, err := webFiles.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	styles, err := webFiles.ReadFile("web/library.css")
	if err != nil {
		t.Fatal(err)
	}
	// 设计稿重构后，应用外壳与内部滚动区规则集中落在 app.css，
	// 布局契约必须同时覆盖它，否则会漏检一屏化回归。
	baseStyles, err := webFiles.ReadFile("web/app.css")
	if err != nil {
		t.Fatal(err)
	}
	content := string(page) + string(script) + string(styles) + string(baseStyles)
	for _, marker := range []string{
		`文件名或消息正文（模糊匹配）`,
		`id="min-size-unit"`,
		`id="max-size-unit"`,
		`value="1048576"`,
		`value="1073741824"`,
		`function sizeFilterBytes(id)`,
		`@media(min-width:1201px)`,
		// 设计稿把会话列表收进 .conv-list 面板，内部滚动交给 .chat-items，
		// 不再由 #chat-list 自己承担 overflow。
		`.chat-items{overflow:auto;flex:1;`,
		// 视图容器：默认不渲染，只有 .active 参与 flex 布局并吃掉剩余高度。
		`.view{display:none;flex:1;min-height:0}`,
		`.view.active{display:flex;flex-direction:column}`,
		`.table-wrap{flex:1;min-height:0;overflow:auto}`,
	} {
		if !strings.Contains(content, marker) {
			t.Fatalf("one-screen/filter contract missing %q", marker)
		}
	}
}

func TestDesignDraftShellProvidesFiveViewsAndGlobalSearch(t *testing.T) {
	page, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	script, err := webFiles.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	baseStyles, err := webFiles.ReadFile("web/app.css")
	if err != nil {
		t.Fatal(err)
	}
	html := string(page)
	js := string(script)
	css := string(baseStyles)

	// 外壳三段式：顶栏 app-bar / 侧栏 nav / 工作区 workspace。
	for _, marker := range []string{
		`<header class="app-bar">`, `<nav class="nav">`, `<main class="workspace"`,
		`id="global-search"`, `class="app-actions"`, `class="nav-foot"`,
	} {
		if !strings.Contains(html, marker) {
			t.Fatalf("design shell missing %q", marker)
		}
	}
	// 五个视图：侧栏入口与视图容器必须一一对应，命名以 data-go 为准。
	for _, view := range []string{"conversation", "media", "downloads", "devices", "settings"} {
		if !strings.Contains(html, `data-go="`+view+`"`) {
			t.Fatalf("side nav missing entry for view %q", view)
		}
		if !strings.Contains(html, `id="view-`+view+`"`) {
			t.Fatalf("workspace missing container for view %q", view)
		}
	}
	// 默认只渲染一个视图，避免五个 section 同时撑开页面。
	if strings.Count(html, `class="view active"`) != 1 {
		t.Fatalf("exactly one view may start active, got %d", strings.Count(html, `class="view active"`))
	}
	// 选中态一律走 ARIA，不用自定义 class，保证屏读可用。
	for _, marker := range []string{
		`.nav-item[aria-current="page"]{`,
		`.seg button[aria-selected="true"]{`,
		`.chip[aria-pressed="true"]{`,
	} {
		if !strings.Contains(css, marker) {
			t.Fatalf("aria selection state missing %q", marker)
		}
	}
	// 视图路由：VIEWS 白名单 + go() 收敛，禁止各视图自行切换。
	for _, marker := range []string{
		`const VIEWS=['conversation','media','downloads','devices','settings']`,
		`function go(v,refresh=true)`,
		`aria-current`,
	} {
		if !strings.Contains(js, marker) {
			t.Fatalf("view routing contract missing %q", marker)
		}
	}
	// 全局搜索：顶栏输入框 + 防抖聚合接口。
	for _, marker := range []string{`initGlobalSearch`, `/api/search`, `#global-search`} {
		if !strings.Contains(js, marker) {
			t.Fatalf("global search contract missing %q", marker)
		}
	}
	// 弹层保留原生 <dialog>（app.js 依赖 showModal/close），只套设计稿外观。
	for _, marker := range []string{
		`<dialog id="media-preview" class="modal-dialog">`,
		`<dialog id="directory-dialog" class="modal-dialog">`,
		`.modal-dialog[open]{display:flex`,
	} {
		if !strings.Contains(html, marker) && !strings.Contains(css, marker) {
			t.Fatalf("modal dialog contract missing %q", marker)
		}
	}
}

func TestDownloadManagerOffersFnosFolderPickerAndQueueBatchSelection(t *testing.T) {
	page, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	script, err := webFiles.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	content := string(page) + string(script)
	for _, marker := range []string{
		`id="choose-fnos-directory"`,
		`id="select-all-downloads"`,
		`id="invert-download-selection"`,
		`id="delete-selected-downloads"`,
		`selectedDownloads:new Set()`,
		`/api/downloads/actions`,
		`chooseFnosDirectory`,
		`id="change-download-directory"`,
		`id="download-directory-summary"`,
		`id="directory-dialog"`,
		// 设计稿弹层改用图标关闭按钮；原生 <dialog> 保留，app.js 仍走 showModal()/close()。
		`id="close-directory-dialog"`,
		`state.dirs={root:'',roots:[],directories:[],selected:'',error:e.message||'request failed'}`,
		`function directoryWriteBlocked()`,
		`$('#new-directory-name').disabled=blocked`,
		`$('#create-directory-here').disabled=blocked`,
		`openDirectoryDialog`,
		`id="directory-roots"`,
		`id="directory-children"`,
	} {
		if !strings.Contains(content, marker) {
			t.Fatalf("fnOS directory/queue selection contract missing %q", marker)
		}
	}
}

func TestDownloadDirectoryDialogAndManagerRespectNarrowFnosWindow(t *testing.T) {
	styles, err := webFiles.ReadFile("web/library.css")
	if err != nil {
		t.Fatal(err)
	}
	baseStyles, err := webFiles.ReadFile("web/app.css")
	if err != nil {
		t.Fatal(err)
	}
	deviceStyles, err := webFiles.ReadFile("web/devices.css")
	if err != nil {
		t.Fatal(err)
	}
	page, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	content := string(styles) + string(baseStyles) + string(deviceStyles) + string(page)
	for _, marker := range []string{
		`#directory-dialog:not([open]){display:none}`,
		`#directory-dialog[open]{display:flex`,
		`.directory-manager>.directory-actions{grid-template-columns:1fr}`,
		`.directory-manager>.directory-actions button{width:100%}`,
		`.filters>*{min-width:0}`,
		`.filters{grid-template-columns:minmax(0,1fr) 95px}`,
		`.filters #chat-archive{grid-column:1/-1}`,
		`.device-item>button{flex:0 0 auto;white-space:nowrap}`,
		`href="/app.css?v=1.1.0"`,
		`href="/library.css?v=1.2.2"`,
		`src="/app.js?v=1.1.0"`,
	} {
		if !strings.Contains(content, marker) {
			t.Fatalf("fnOS narrow-window directory layout contract missing %q", marker)
		}
	}
}

func TestModernTelegramThemeKeepsAccessibleDenseLayout(t *testing.T) {
	baseStyles, err := webFiles.ReadFile("web/app.css")
	if err != nil {
		t.Fatal(err)
	}
	conversationStyles, err := webFiles.ReadFile("web/conversation.css")
	if err != nil {
		t.Fatal(err)
	}
	libraryStyles, err := webFiles.ReadFile("web/library.css")
	if err != nil {
		t.Fatal(err)
	}
	deviceStyles, err := webFiles.ReadFile("web/devices.css")
	if err != nil {
		t.Fatal(err)
	}
	page, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	content := string(baseStyles) + string(conversationStyles) + string(libraryStyles) + string(deviceStyles) + string(page)
	for _, marker := range []string{
		// 设计令牌：强调色与表面层级由 :root 统一定义，旧变量降为别名。
		`--accent:#4a9eff`,
		`--accent-hover:#6bb0ff`,
		`--elevated:#1c2734`,
		`--tg-accent:var(--accent)`,
		`--tg-action:var(--accent)`,
		// 深/亮双主题：亮色主题必须作为独立覆盖层存在。
		`:root[data-theme="light"]`,
		// 无障碍与降级契约保持不变。
		`button:focus-visible,input:focus-visible,select:focus-visible`,
		`@media (prefers-reduced-motion:reduce)`,
		`scrollbar-color:var(--line-strong) transparent`,
		`.conversation-timeline{background-color:var(--conversation-bg)`,
		`.message-bubble{box-shadow:var(--shadow-soft)`,
		`.view-tabs .tab.active:hover:not(:disabled){background:var(--tg-action)`,
		`.view-tabs .tab.active:focus-visible{box-shadow:0 0 0 3px var(--accent-soft),0 5px 14px var(--accent-soft)}`,
		`.directory-manager{background:var(--surface-soft)`,
		`.device-item{background:var(--surface-soft)`,
		`.file-details:hover:not(:disabled),.directory-item:hover:not(:disabled){transform:none`,
		`.directory-item.active:focus-visible{box-shadow:0 0 0 3px var(--accent-soft),inset 3px 0 var(--tg-accent)}`,
		// fnOS 窄窗口布局契约：顶栏与状态区必须可换行，退出按钮保持右对齐。
		`@media (max-width:760px){`,
		`header{flex-wrap:wrap;align-items:flex-start;padding:14px 16px}`,
		`.status{width:100%;flex-direction:row;align-items:center;flex-wrap:wrap}`,
		`.status #logout{margin-left:auto}`,
		`main{grid-template-columns:1fr;gap:10px;padding:10px}`,
		`href="/app.css?v=1.1.0"`,
		`href="/conversation.css?v=1.2.2"`,
		`href="/library.css?v=1.2.2"`,
		`href="/devices.css?v=1.2.2"`,
		`src="/fnos.js?v=1.1.0"`,
		`src="/app.js?v=1.1.0"`,
	} {
		if !strings.Contains(content, marker) {
			t.Fatalf("modern Telegram theme contract missing %q", marker)
		}
	}
}
