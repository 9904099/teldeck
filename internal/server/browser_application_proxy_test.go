package server

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/9904099/teldeck/internal/account"
	"github.com/9904099/teldeck/internal/tgclient"
)

// Real UI + real proxy persistence, no Telegram accounts and no external network.
func TestBrowserApplicationProxyWithoutAccount(t *testing.T) {
	browser := os.Getenv("TELEGRAM_TEST_BROWSER")
	if browser == "" {
		t.Skip("requires isolated headless browser")
	}
	_, cat, q, _, scheduler := testApp(t)
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	service := tgclient.NewService(ctx, account.NewStore(filepath.Join(dir, "accounts")), cat, dir)
	app := NewApp(Dependencies{Context: ctx, Catalog: cat, Queue: q, Telegram: service, Scheduler: scheduler, DownloadDir: filepath.Join(dir, "downloads")})
	defer app.Shutdown(context.Background())
	page, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	page = bytes.Replace(page, []byte("</body>"), []byte(`<script src="/application-proxy-driver.js"></script></body>`), 1)
	driver := `(async()=>{
 const wait=async(fn)=>{for(let i=0;i<300;i++){if(fn())return;await new Promise(r=>setTimeout(r,20))}throw new Error('condition timeout')};
 const assert=(ok,message)=>{if(!ok)throw new Error(message)};
 try {
  go('settings');
  assert(!document.querySelector('#proxy-account'),'proxy still bound to account selector');
  assert(!document.querySelector('#account-form [name="proxy_url"]'),'account form still owns proxy');
  const input=document.querySelector('#proxy-edit-url');assert(input.type==='text','proxy input should be visible');
  for(const [label,url] of [['app-proxy-one','socks5://127.0.0.1:9'],['app-proxy-two','http://127.0.0.1:10']]) {
   document.querySelector('#proxy-label').value=label;input.value=url;
   document.querySelector('#proxy-form').dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}));
   await wait(()=>document.querySelector('#proxy-list').textContent.includes(label)&&!document.querySelector('#proxy-form button[type="submit"]').disabled);
  }
  assert(state.account===null,'proxy creation required or selected account');
  assert(!document.querySelector('#proxy-list').textContent.includes('已连接'),'saving a proxy falsely connected');
  const el=document.createElement('pre');el.id='application-proxy-result';el.textContent=JSON.stringify({ok:true,noAccountRequired:true,applicationScoped:true,twoProfilesVisible:true,visibleInput:true});document.body.append(el);
 }catch(error){const el=document.createElement('pre');el.id='application-proxy-result';el.textContent=JSON.stringify({ok:false,error:String(error),notice:document.querySelector('#notice').textContent});document.body.append(el)}
})();`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html")
			w.Write(page)
			return
		}
		if r.URL.Path == "/application-proxy-driver.js" {
			w.Header().Set("Content-Type", "application/javascript")
			w.Write([]byte(driver))
			return
		}
		app.ServeHTTP(w, r)
	}))
	defer server.Close()
	runCtx, stop := context.WithTimeout(ctx, 35*time.Second)
	defer stop()
	command := exec.CommandContext(runCtx, browser, "--headless", "--no-sandbox", "--disable-gpu", "--disable-software-rasterizer", "--disable-dev-shm-usage", "--disable-background-networking", "--no-first-run", "--user-data-dir="+filepath.Join(t.TempDir(), "browser"), "--window-size=1280,900", "--virtual-time-budget=12000", "--dump-dom", server.URL)
	var out, errors bytes.Buffer
	command.Stdout = &out
	command.Stderr = &errors
	if err := command.Run(); err != nil {
		t.Fatalf("browser %v %s", err, errors.String())
	}
	match := regexp.MustCompile(`<pre id="application-proxy-result">(.*?)</pre>`).FindStringSubmatch(out.String())
	if len(match) != 2 {
		t.Fatalf("no browser result; bytes=%d %s", out.Len(), errors.String())
	}
	var result struct {
		OK bool `json:"ok"`
	}
	body := html.UnescapeString(match[1])
	if err := json.Unmarshal([]byte(body), &result); err != nil || !result.OK {
		t.Fatal(body, err)
	}
	list := requestJSON(t, app, "GET", "/api/proxies", nil)
	var saved struct {
		Items []tgclient.ProxyView `json:"items"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &saved); err != nil || len(saved.Items) != 2 {
		t.Fatal("profiles not persisted", err, list.Body.String())
	}
	t.Log("real headless browser + real app store:", body)
}
