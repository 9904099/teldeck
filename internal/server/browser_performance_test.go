package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/account"
	"github.com/9904099/teldeck/internal/catalog"
	"github.com/9904099/teldeck/internal/queue"
)

// Opt-in real headless browser + real HTTP/catalog with synthetic data only.
// Run the compiled test binary inside the task's network-none Edge container.
func TestBrowserInteractionPerformance(t *testing.T) {
	browser := os.Getenv("TELEGRAM_TEST_BROWSER")
	if browser == "" {
		t.Skip("set TELEGRAM_TEST_BROWSER in an isolated browser container")
	}
	h, cat, q, tg, _ := testApp(t)
	ctx := context.Background()
	tg.accounts = []account.Public{{ID: "a", Label: "fixture"}}
	tg.state.AccountID = "a"
	tg.state.Status = "authorized"
	if err := cat.UpsertChats(ctx, []catalog.Chat{{AccountID: "a", ID: 7, Title: "Performance fixture", Kind: "channel", UpdatedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	var messages []catalog.Message
	var media []catalog.Media
	for i := int64(1); i <= 100; i++ {
		stamp := time.Date(2026, 1, 1, 0, 0, int(i), 0, time.UTC)
		messages = append(messages, catalog.Message{AccountID: "a", ChatID: 7, ID: i, SenderName: "fixture", Text: fmt.Sprintf("Fixture %d", i), Date: stamp})
		media = append(media, catalog.Media{AccountID: "a", ChatID: 7, MessageID: i, FileName: fmt.Sprintf("fixture-%d.png", i), MIMEType: "image/png", MediaType: "photo", Size: 1, Date: stamp})
	}
	if err := cat.UpsertMessages(ctx, messages); err != nil {
		t.Fatal(err)
	}
	if err := cat.UpsertMedia(ctx, media); err != nil {
		t.Fatal(err)
	}
	// The standard test app owns this directory; /download-directories returns it.
	wr := requestJSON(t, h, "GET", "/api/download-directories", nil)
	var directories downloadDirectoryList
	if err := json.Unmarshal(wr.Body.Bytes(), &directories); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 20; i++ {
		target := filepath.Join(directories.Root, fmt.Sprintf("fixture-%d.txt", i))
		if err := os.WriteFile(target, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := q.Add(ctx, queue.Task{ID: fmt.Sprintf("fixture-%d", i), AccountID: "a", FileName: filepath.Base(target), TargetPath: target, TempPath: target + ".part", ExpectedSize: 1, DownloadedBytes: 1, Status: queue.StatusCompleted}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	page = bytes.Replace(page, []byte("</body>"), []byte(`<script src="/perf-driver.js"></script></body>`), 1)
	driver := `(async()=>{
 const wait=async(fn)=>{for(let i=0;i<300;i++){if(fn())return;await new Promise(r=>setTimeout(r,20))}throw new Error('wait condition expired')};
 const assert=(value,message)=>{if(!value)throw new Error(message)};
 try {
  await wait(()=>document.querySelector('#account-list .list-item'));
  document.querySelector('#account-list .list-item').click();
  await wait(()=>state.account==='a'&&state.chats?.length);
  await selectChat(state.chats[0]);
  await wait(()=>state.messages.length===100);
  await loadConversation();
  const timeline=document.querySelector('#conversation-timeline'),row=timeline.firstElementChild;
  timeline.scrollTop=120;const before=timeline.scrollTop;
  const start=performance.now();await loadConversation();const refreshMS=performance.now()-start;
  assert(timeline.firstElementChild===row,'unchanged message row was replaced');
  assert(Math.abs(timeline.scrollTop-before)<=1,'reading scroll position moved');
  go('downloads');document.querySelector('#download-files-tab').click();
  await wait(()=>state.files.length===20);
  const list=document.querySelector('#download-file-list'),checkbox=list.querySelector('input');
  const first=list.firstElementChild;const selectStart=performance.now();checkbox.click();const selectMS=performance.now()-selectStart;
  assert(checkbox.isConnected&&list.firstElementChild===first,'file checkbox rebuilt list');
  assert(checkbox.checked&&state.selectedFiles.size===1,'file selection did not apply');
  go('media');await loadMedia();
  const mediaCheckbox=document.querySelector('#media-body input');mediaCheckbox.click();
  await wait(()=>state.media.some(m=>m.selected));
  const out=document.createElement('pre');out.id='perf-result';out.textContent=JSON.stringify({ok:true,messages:state.messages.length,files:state.files.length,retainedMessageRow:true,retainedFileCheckbox:true,scrollPreserved:true,refreshMS,fileSelectMS:selectMS});document.body.append(out);
 }catch(error){const out=document.createElement('pre');out.id='perf-result';out.textContent=JSON.stringify({ok:false,error:String(error),account:state.account,view:state.view,notice:document.querySelector('#notice').textContent});document.body.append(out)}
})();`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/":
			w.Header().Set("Content-Type", "text/html")
			w.Write(page)
		case r.URL.Path == "/perf-driver.js":
			w.Header().Set("Content-Type", "application/javascript")
			w.Write([]byte(driver))
		case strings.HasSuffix(r.URL.Path, "/content"):
			w.Header().Set("Content-Type", "image/svg+xml")
			w.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16"><rect width="16" height="16" fill="blue"/></svg>`))
		default:
			h.ServeHTTP(w, r)
		}
	}))
	defer server.Close()
	cmdCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	command := exec.CommandContext(cmdCtx, browser, "--headless", "--no-sandbox", "--disable-gpu", "--disable-software-rasterizer", "--disable-dev-shm-usage", "--disable-background-networking", "--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "edge"), "--window-size=1280,900", "--virtual-time-budget=12000", "--dump-dom", server.URL)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		t.Fatalf("browser failed: %v %s", err, stderr.String())
	}
	match := regexp.MustCompile(`<pre id="perf-result">(.*?)</pre>`).FindStringSubmatch(stdout.String())
	if len(match) != 2 {
		t.Fatalf("browser produced no result (DOM bytes=%d): %s", stdout.Len(), stderr.String())
	}
	var result struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	payload := html.UnescapeString(match[1])
	if err := json.Unmarshal([]byte(payload), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK {
		t.Fatal(payload)
	}
	selected, err := cat.ListSelected(ctx, "a", 7)
	if err != nil || len(selected) != 1 {
		t.Fatalf("browser selection not persisted: count=%d err=%v", len(selected), err)
	}
	t.Logf("real headless browser + synthetic HTTP fixture: %s; persisted media selection=1", payload)
}
