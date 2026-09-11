const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const {setup,source}=require('./proxy_ui_helpers.cjs');
test('application proxy static contract removes every account association',()=>{
 const html=fs.readFileSync(path.join(__dirname,'../internal/server/web/index.html'),'utf8');
 assert.match(html,/<h3>应用代理<\/h3>/);
 for(const marker of ['proxy-account','id="proxy-url"','name="proxy_url"','0600 账号文件','账号代理'])assert.ok(!html.includes(marker),marker);
 for(const marker of ['proxy_configured','syncProxyAccounts',"f.get('proxy_url')",'proxy-account'])assert.ok(!source.includes(marker),marker);
 assert.match(html,/所有账号/);assert.match(html,/应用代理文件/);
 const manifest=fs.readFileSync(path.join(__dirname,'../packaging/fnos/manifest'),'utf8');
 const version=manifest.match(/^version\s*=\s*(\S+)/m)[1];
 assert.ok(html.includes(`/app.js?v=${version}"`));assert.ok(html.includes(`/app.css?v=${version}"`));
});
test('no accounts needed to save; payload excludes account and never connects',async()=>{
 const calls=[];const ui=setup(async(url,opts)=>{calls.push({url,opts});return {items:[],state:'direct',migration_required:false}});
 ui.$('#proxy-edit-url').value='socks5://localhost:1080';ui.$('#proxy-label').value='local';
 await ui.$('#proxy-form').onsubmit({preventDefault(){},currentTarget:ui.$('#proxy-form')});
 assert.deepEqual(calls.map(c=>c.url),['/api/proxies','/api/proxies']);
 assert.deepEqual(JSON.parse(calls[0].opts.body),{label:'local',proxy_url:'socks5://localhost:1080'});
});
test('enabled is configuration only, auth cannot masquerade as connection',()=>{
 const {run}=setup(async()=>({items:[]}));
 assert.equal(run("proxyButtonState({active:true,state:'enabled'}).text"),'已启用（未验证） · 断开');
 assert.doesNotMatch(run("proxyButtonState({active:true,state:'awaiting_auth'}).text"),/登录|已连接/);
});
test('migration conflict is visible without auto-selecting a legacy proxy',async()=>{
 const calls=[];const ui=setup(async(url,opts)=>{calls.push({url,opts});return {items:[{id:'old1',active:false,state:'disconnected'}],state:'direct',migration_required:true}});
 await ui.run('loadProxies()');
 assert.match(ui.$('#proxy-status').textContent,/不同旧代理.*点击.*选择/);
 assert.equal(calls.length,1);assert.equal(calls[0].url,'/api/proxies');assert.equal(calls[0].opts.method,undefined);
});
test('mutation invalidates old poll without selecting or starting accounts',async()=>{
 let resolve;const calls=[];const ui=setup(async(url,opts)=>{calls.push(url);if(calls.length===1)return new Promise(r=>resolve=r);return {items:[{id:'new',active:true,state:'enabled'}],state:'enabled'}});
 ui.context.refreshAccountState=()=>{throw Error('account refresh is not a proxy probe')};
 const old=ui.run('loadProxies()');await ui.run("connectProxy('new')");resolve({items:[{id:'old',active:true,state:'connected'}]});await old;
 assert.equal(ui.run('proxyItems[0].id'),'new');assert.deepEqual(calls,['/api/proxies','/api/proxies/new/connect','/api/proxies']);
});

test('failed readback after switch remains unknown rather than restoring old connected label',async()=>{
 const ui=setup(async(url,opts)=>{if(opts?.method)return {};throw Error('offline')});
 await ui.run("connectProxy('p1')");
 assert.match(ui.$('#proxy-list').children[0].text,/读取失败/);
 assert.match(ui.$('#proxy-status').textContent,/未知/);
});
test('settings entry loads global proxies immediately without waiting for account read',()=>{
 const go=source.slice(source.indexOf('function go('),source.indexOf('function setView('));
 assert.match(go,/if\(v==='settings'\)loadProxies\(\)/);
});
