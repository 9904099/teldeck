const {test}=require('node:test');
const assert=require('node:assert/strict'),fs=require('node:fs'),vm=require('node:vm'),path=require('node:path');
const source=fs.readFileSync(path.join(__dirname,'../internal/server/web/app.js'),'utf8');
// Minimal DOM tracks identity/mutations, not layout, painting or browser FPS.
function setup(respond=async()=>[]){
  const metrics={created:0,replaced:0,moved:0,scrolled:0},elements=new Map(),timers=new Map(),listeners={};let clock=0;
  class Element {
    constructor(tag='div'){this.tagName=tag.toUpperCase();this.children=[];this.dataset={};this.style={};this.attributes={};this.listeners={};this.className='';this.value='';this._text='';this._scroll=0;this.scrollHeight=10000;this.clientHeight=500;this.open=false;this.disabled=false;this.checked=false;metrics.created++;
      this.classList={contains:n=>this.className.split(' ').includes(n),add:(...ns)=>ns.forEach(n=>this.classList.toggle(n,true)),remove:(...ns)=>ns.forEach(n=>this.classList.toggle(n,false)),toggle:(n,on)=>{const set=new Set(this.className.split(' ').filter(Boolean));const add=on===undefined?!set.has(n):on;add?set.add(n):set.delete(n);this.className=[...set].join(' ');return add}};
    }
    [Symbol.for('nodejs.util.inspect.custom')](){return `<${this.tagName} ${this.className}>`}
    set innerHTML(_){throw new Error('HTML parsing is forbidden in text-first UI tests')}
    set textContent(v){this._text=String(v);for(const c of this.children)c.parentNode=null;this.children=[]}
    get textContent(){return this._text+this.children.map(c=>c.textContent).join('')}
    get parentElement(){return this.parentNode}
    get firstChild(){return this.children[0]||null}
    get nextSibling(){return this.parentNode?.children[this.parentNode.children.indexOf(this)+1]||null}
    set scrollTop(v){this._scroll=v;metrics.scrolled++} get scrollTop(){return this._scroll}
    append(...items){for(const item of items){if(item.tagName==='#FRAGMENT'){this.append(...[...item.children]);continue}item.remove();item.parentNode=this;this.children.push(item);metrics.moved++}}
    prepend(item){this.insertBefore(item,this.firstChild)}
    insertBefore(item,before){if(item===before)return;item.remove();const i=before?this.children.indexOf(before):this.children.length;assert.ok(i>=0,'insert target belongs to parent');this.children.splice(i,0,item);item.parentNode=this;metrics.moved++}
    remove(){if(this.parentNode){const p=this.parentNode;p.children.splice(p.children.indexOf(this),1);this.parentNode=null}}
    replaceChildren(...items){for(const c of this.children)c.parentNode=null;this.children=[];this._text='';metrics.replaced++;this.append(...items)}
    replaceWith(item){const p=this.parentNode;p.insertBefore(item,this);this.remove()}
    setAttribute(k,v){this.attributes[k]=String(v)} removeAttribute(k){delete this.attributes[k]} getAttribute(k){return this.attributes[k]??null}
    matches(s){if(s.startsWith('.'))return this.classList.contains(s.slice(1));if(s==='input[type="checkbox"]')return this.tagName==='INPUT'&&this.type==='checkbox';return this.tagName===s.toUpperCase()}
    querySelectorAll(s){return this.children.flatMap(c=>[...(c.matches(s)?[c]:[]),...c.querySelectorAll(s)])}
    querySelector(s){return this.querySelectorAll(s)[0]||null}
    addEventListener(k,f){(this.listeners[k]??=[]).push(f)}
    async emit(k,extra={}){const event={target:this,currentTarget:this,preventDefault(){},stopPropagation(){},...extra};if(this['on'+k])await this['on'+k](event);for(const f of this.listeners[k]||[])await f(event)}
    click(){return this.emit('click')} contains(item){return item===this||this.children.some(c=>c.contains(item))}
    showModal(){this.open=true} close(){this.open=false} focus(){document.activeElement=this} pause(){} load(){}
  }
  const $=s=>{if(!elements.has(s)){const el=new Element();el.id=s.slice(1);elements.set(s,el)}return elements.get(s)};
  const searchParent=new Element();searchParent.append($('#global-search'));$('#theme-toggle').append(Object.assign(new Element('i'),{className:'dot'}));
  const document={hidden:false,documentElement:new Element('html'),createElement:tag=>new Element(tag),createDocumentFragment:()=>new Element('#fragment'),createTextNode:text=>Object.assign(new Element('#text'),{textContent:text}),querySelector:$,querySelectorAll:()=>[],addEventListener:(k,f)=>(listeners[k]??=[]).push(f)};
  const calls=[];const ctx=vm.createContext({document,console,URLSearchParams,AbortController,performance:{now:()=>clock},Date,Math,Option:function(text,value){return Object.assign(new Element('option'),{textContent:text,value})},localStorage:{getItem(){return null},setItem(){},removeItem(){}},location:{replace(){},origin:'https://example.invalid'},window:{},confirm:()=>true,setTimeout:(fn,delay)=>{const id=++clock;timers.set(id,{fn,delay,repeat:false});return id},clearTimeout:id=>timers.delete(id),setInterval:(fn,delay)=>{const id=++clock;timers.set(id,{fn,delay,repeat:true});return id},clearInterval:id=>timers.delete(id),fetch:async(url,opts)=>{calls.push({url,opts});const data=await respond(url,opts);return {status:200,ok:true,headers:{get:()=> 'application/json'},json:async()=>data}}});
  vm.runInContext(source.replace("bootstrap().catch(e=>notice(e.message,true));",''),ctx);
  const run=s=>vm.runInContext(s,ctx),state=run('state');
  return {$,document,state,calls,metrics,timers,run,async tick(delay){for(const [id,t]of [...timers])if(t.delay===delay){if(!t.repeat)timers.delete(id);await t.fn()}await flush()},async emit(k,event={}){for(const f of listeners[k]||[])await f(event);await flush()}};
}
const flush=async()=>{for(let i=0;i<20;i++)await Promise.resolve()};
function defer(){let resolve,reject;const promise=new Promise((a,b)=>{resolve=a;reject=b});return {promise,resolve,reject}}
function media(id){return {account_id:'a',chat_id:1,message_id:id,file_name:`${id}.jpg`,media_type:'photo',mime_type:'image/jpeg',size:100,date:'2026-01-01',selected:false}}
function messages(count){return Array.from({length:count},(_,i)=>({id:i+1,date:'2026-01-01',sender_name:'fixture',media:media(i+1)}))}
function defaults(url){if(url==='/api/auth/session')return {csrf_token:'fixture',auth_enabled:true};if(url==='/api/health')return {version:'fixture'};if(url.endsWith('/status'))return {status:'authorized'};if(url.includes('/media/sync'))return {status:'syncing',indexed:0};if(url.includes('/messages?')||url.includes('/media?'))return {items:[],total:0};if(url==='/api/download-directories')return {root:'/data',selected:'',directories:[],roots:['/data']};return []}
function selected(ui){Object.assign(ui.state,{account:'a',chat:1,chatTitle:'one',selection:1})}

test('conversation status describes synchronization, never proxy connectivity',()=>{
  const ui=setup();
  for(const [status,indexed,label] of [
    ['idle',0,'尚未同步'],['syncing',0,'正在同步对话'],
    ['connected',0,'对话已同步'],['connected',3,'对话已同步 · 新增 3 个媒体'],
    ['failed',0,'对话同步失败 · 自动重试']
  ]){
    ui.run(`setConversationStatus('${status}',${indexed})`);
    assert.equal(ui.$('#conversation-status').textContent,label);
    assert.equal(ui.state.connectionStatus,status,'preserve backend status vocabulary');
  }
});
test('empty timeline and sync request failures do not report a connection outage',async()=>{
  const ui=setup(async()=>{throw Error('sync unavailable')});selected(ui);
  ui.run("setConversationStatus('syncing');renderConversation()");
  assert.match(ui.$('#conversation-timeline').textContent,/正在加载对话/);
  assert.doesNotMatch(ui.$('#conversation-timeline').textContent,/连接/);
  for(const action of ["connectConversation({id:1})","refreshConversation('a',1)"]){
    await ui.run(action);ui.run('renderConversation()');
    assert.equal(ui.$('#notice').textContent,'对话同步失败，正在自动重试');
    assert.match(ui.$('#conversation-timeline').textContent,/对话同步失败/);
    assert.doesNotMatch(ui.$('#conversation-timeline').textContent,/连接/);
    assert.ok([...ui.timers.values()].some(t=>t.delay>=5000),'retain automatic retry');
  }
});
test('chat switching syncs the latest chat without proxy connect/disconnect or account start/stop',async()=>{
  const ui=setup(async url=>defaults(url));selected(ui);
  for(const id of [2,3]){ui.run(`selectChat({id:${id},title:'chat ${id}'})`);await flush()}
  const writes=ui.calls.filter(c=>c.opts.method==='POST');
  assert.equal(writes.length,2);
  for(const [i,call] of writes.entries()){
    const url=new URL(call.url,'https://example.invalid');
    assert.equal(url.pathname,`/api/accounts/a/chats/${i+2}/media/sync`);
    assert.equal(url.searchParams.get('selection'),String(i+2));
  }
  assert.equal(ui.calls.some(c=>/\/proxies(?:\/|$)|\/(?:start|stop|connect|disconnect)(?:\?|$)/.test(c.url)),false);
});
test('hiding the page only cancels conversation polling; return resumes sync reads without disconnecting',async()=>{
  const ui=setup(async url=>defaults(url));selected(ui);
  ui.run("scheduleConversation('a',1,1,15000,true)");
  ui.document.hidden=true;await ui.emit('visibilitychange');await ui.tick(15000);
  assert.equal(ui.calls.length,0);
  assert.equal([...ui.timers.values()].some(t=>t.delay===15000),false);
  ui.document.hidden=false;await ui.emit('visibilitychange');
  assert.ok(ui.calls.some(c=>c.url==='/api/accounts/a/chats/1/media/sync'));
  assert.ok(ui.calls.some(c=>c.url.includes('/messages?')));
  assert.ok(ui.calls.every(c=>(c.opts.method||'GET')==='GET'),'visibility must not mutate proxy/account lifecycle');
});
test('account selection retains start requests without stop; subsequent chat selection only syncs',async()=>{
  const ui=setup(async url=>defaults(url));
  // The frontend requests start each time; server-side idempotency is not proved by this DOM test.
  await ui.run("selectAccount('a')");await ui.run("selectAccount('a')");await flush();
  assert.deepEqual(ui.calls.filter(c=>c.opts.method==='POST').map(c=>c.url),[
    '/api/accounts/a/start','/api/accounts/a/start'
  ]);
  ui.calls.length=0;ui.run("selectChat({id:1,title:'one'})");await flush();
  const writes=ui.calls.filter(c=>c.opts.method==='POST');
  assert.equal(writes.length,1);assert.match(writes[0].url,/\/chats\/1\/media\/sync\?/);
  assert.equal(ui.calls.some(c=>/\/proxies(?:\/|$)|\/(?:start|stop|connect|disconnect)(?:\?|$)/.test(c.url)),false);
});

function waitingTask(id='wait'){return {id,status:'network_wait',file_name:`${id}.mp4`,target_path:`/data/${id}.mp4`,expected_size:100,downloaded_bytes:40,last_error:'temporary network interruption'}}
test('network wait is a nonterminal queue task with honest progress and pause/cancel controls',async()=>{
  const tasks=[waitingTask()],ui=setup(async url=>url==='/api/downloads'?tasks:defaults(url));ui.state.dirs.root='/data';
  await ui.run('loadDownloads()');
  const row=ui.$('#download-list').children[0];
  assert.match(row.querySelector('.dl-status').textContent,/等待网络恢复/);
  assert.doesNotMatch(row.textContent,/下载失败|已完成|已连接/);
  assert.equal(row.classList.contains('done'),false);
  assert.equal(row.querySelector('.progress').classList.contains('done'),false);
  assert.equal(row.querySelector('.dl-pct').textContent,'40.0%');
  assert.equal(row.querySelector('.dl-speed').textContent,'');
  const buttons=row.querySelector('.download-actions').children;
  assert.deepEqual(buttons.map(b=>b.textContent),['暂停','取消']);
  for(const b of buttons)await b.click();
  assert.deepEqual(ui.calls.filter(c=>c.opts.method==='POST').map(c=>JSON.parse(c.opts.body).action),['pause','cancel']);
  ui.run('updateNavCounts()');assert.equal(ui.$('#nav-cnt-downloads').textContent,'1');
  ui.run("setDownloadView('completed')");assert.equal(ui.run('visibleDownloads().length'),0);
  ui.run("setDownloadView('queue')");assert.equal(ui.run('visibleDownloads().length'),1);
});
test('polling running to network wait to recovery clears stale speed and only completes on completed',async()=>{
  const task={...waitingTask(),status:'running',last_error:''},ui=setup(async()=>[{...task}]);ui.state.dirs.root='/data';
  await ui.run('loadDownloads()');ui.state.selectedDownloads.add('wait');
  assert.ok(ui.state.dlSeen.wait);
  task.status='network_wait';await ui.run('loadDownloads()');
  let row=ui.$('#download-list').children[0];
  assert.match(row.querySelector('.dl-status').textContent,/等待网络恢复/);
  assert.equal(row.querySelector('.dl-speed').textContent,'');assert.equal(ui.state.dlSeen.wait,undefined);
  assert.equal(ui.state.selectedDownloads.has('wait'),true);
  await ui.run('loadDownloads()');assert.equal(ui.$('#download-list').children[0],row);
  task.status='running';task.downloaded_bytes=60;await ui.run('loadDownloads()');
  row=ui.$('#download-list').children[0];assert.match(row.querySelector('.dl-status').textContent,/正在下载/);
  assert.equal(row.querySelector('.dl-speed').textContent,'测速中…');
  task.status='completed';task.downloaded_bytes=100;await ui.run('loadDownloads()');
  assert.equal(ui.run('visibleDownloads().length'),0);assert.equal(ui.state.selectedDownloads.size,0);
  ui.run("setDownloadView('completed')");assert.equal(ui.$('#download-list').children[0].classList.contains('done'),true);
});
test('network waiting tasks require pause or cancel before deletion',async()=>{
  const ui=setup();ui.state.dirs.root='/data';ui.state.downloads=[waitingTask()];ui.state.selectedDownloads.add('wait');
  await ui.run('deleteSelectedDownloads()');
  assert.equal(ui.calls.length,0);assert.match(ui.$('#notice').textContent,/请先暂停或取消/);
});
test('network wait search result uses translated status and opens queue, not completed',async()=>{
  const ui=setup(async url=>url.startsWith('/api/search?')?{results:[{kind:'download',id:'wait',title:'waiting.mp4',sub:'network_wait'}]}:defaults(url));
  await search(ui,'waiting');const panel=searchPanel(ui),row=panel.querySelector('.gsearch-item');
  assert.equal(row.querySelector('.gsearch-sub').textContent,'等待网络恢复');
  await row.click();assert.equal(ui.state.downloadView,'queue');assert.equal(ui.state.view,'downloads');
});
test('batch start keeps automatic network recovery unchanged without reporting failure',async()=>{
  const tasks=[waitingTask(),{...waitingTask('paused'),status:'paused'}];
  const ui=setup(async(url,opts)=>{
    if(url==='/api/downloads/actions'){assert.deepEqual(JSON.parse(opts.body),{ids:['wait','paused'],action:'start'});return {updated:1,unchanged:1,failed:0,results:[{id:'wait',unchanged:true},{id:'paused'}]}}
    return url==='/api/downloads'?tasks:defaults(url);
  });ui.state.dirs.root='/data';ui.state.downloads=tasks;ui.state.selectedDownloads=new Set(['wait','paused']);
  await ui.run("batchDownloadAction('start')");
  assert.equal(ui.$('#download-action-result').textContent,'开始：成功 1 个，无需变更 1 个，失败 0 个');
  assert.equal(ui.$('#notice').classList.contains('error'),false);
  assert.equal(ui.$('#start-selected-downloads').disabled,false);
  assert.equal(ui.state.downloads[0].status,'network_wait');
});
test('batch pause accepts network wait while real partial failures remain visible',async()=>{
  for(const failed of [0,1]){
    const tasks=[waitingTask()],ui=setup(async(url,opts)=>{
      if(url==='/api/downloads/actions'){assert.equal(JSON.parse(opts.body).action,'pause');return {updated:failed?0:1,unchanged:0,failed,results:[failed?{id:'wait',error:'真实操作错误'}:{id:'wait'}]}}
      return url==='/api/downloads'?tasks:defaults(url);
    });ui.state.dirs.root='/data';ui.state.downloads=tasks;ui.state.selectedDownloads.add('wait');
    await ui.run("batchDownloadAction('pause')");
    assert.match(ui.$('#download-action-result').textContent,new RegExp(`失败 ${failed} 个`));
    assert.equal(ui.$('#notice').classList.contains('error'),!!failed);
    if(failed)assert.match(ui.$('#download-action-result').textContent,/真实操作错误/);
  }
});

test('source diagnostic stages use strict whitelist and never reflect unknown suffixes',()=>{
  const ui=setup();
  for(const code of ['source_probe_failed','source_probe_storage_failed','source_probe_catalog_missing']){
    for(const [stage,label] of Object.entries({resolve:'解析来源',bind:'绑定源信息',stat:'检查本地文件',read:'读取源数据'})){
      assert.match(ui.run(`downloadErrorText('${code}:${stage}')`),new RegExp(label));
    }
  }
  assert.equal(ui.run("downloadErrorText('source_unavailable')"),'恢复探测失败（历史原因未保留）');
  assert.match(ui.run("downloadErrorText('source_probe_read_failed:read')"),/读取源数据/);
  for(const raw of ['source_probe_failed:unknown-private-detail','source_probe_read_failed:resolve','source_probe_unknown:private-detail']){
    assert.equal(ui.run(`downloadErrorText(${JSON.stringify(raw)})`),'源校验失败（诊断代码未识别，请检查）');
  }
});
test('notifications cap arbitrary diagnostic length',()=>{
  const ui=setup();ui.run(`notice(${JSON.stringify('long diagnostic '.repeat(500))},true)`);
  assert.ok(ui.$('#notice').textContent.length<=180);
});
test('large batch failures have short toast and persistent collapsed safe scrollable details',async()=>{
  const literal='<b>literal file</b>';
  const tasks=Array.from({length:62},(_,i)=>({...waitingTask(String(i)),file_name:literal,status:'blocked_source_changed'}));
  const errors=tasks.map(t=>({id:t.id,error:'existing target size differs from expected source '+literal}));
  const ui=setup(async url=>url==='/api/downloads/actions'?{updated:0,unchanged:0,failed:62,results:errors}:url==='/api/downloads'?tasks:defaults(url));
  ui.state.dirs.root='/data';ui.state.downloads=tasks;ui.state.selectedDownloads=new Set(tasks.map(t=>t.id));
  await ui.run("batchDownloadAction('start')");
  assert.ok(ui.$('#notice').textContent.length<100,'toast must not concatenate task errors');
  assert.doesNotMatch(ui.$('#notice').textContent,/literal/);
  const result=ui.$('#download-action-result'),details=result.querySelector('details');
  assert.ok(details,'persistent expandable details');assert.equal(details.open,false);
  const list=details.querySelector('.download-error-list');assert.equal(list.children.length,62);
  assert.match(list.children[0].textContent,/目标文件大小/);
  assert.ok(list.children[0].textContent.includes(literal));
  assert.equal(list.querySelector('b'),null,'untrusted markup must remain literal text');
  await ui.tick(4200);await ui.run('loadDownloads(true)');assert.equal(result.querySelector('details'),details);
  const css=fs.readFileSync(path.join(__dirname,'../internal/server/web/app.css'),'utf8');
  assert.match(css,/\.download-error-list\s*\{[^}]*max-height:[^;}]+[;}]/);
  assert.match(css,/\.download-error-list\s*\{[^}]*overflow-y:\s*auto/);
});
test('blocked rows explain concrete conflicts and do not offer blind retry; failed still retries',()=>{
  const ui=setup();
  for(const [raw,label] of [
    ['existing target size differs from expected source','目标文件大小'],
    ['existing target is not owned by a fully downloaded task','归属'],
    ['part file is larger than expected source','临时文件'],
    ['','历史原因未保留'],
    ['source_probe_failed','源校验失败'],
    ['source_probe_storage_failed','存储'],
    ['source_probe_catalog_missing','索引'],
    ['source_probe_read_failed','读取'],
    ['source_unavailable','历史原因未保留']
  ]){
    const row=ui.run(`createDownloadRow(${JSON.stringify({...waitingTask(),status:'blocked_source_changed',last_error:raw})})`);
    assert.match(row.textContent,new RegExp(label));
    assert.equal(row.querySelector('.download-actions').children.length,0);
    assert.match(row.querySelector('.dl-status').textContent,/需检查/);
  }
  const row=ui.run(`createDownloadRow(${JSON.stringify({...waitingTask(),status:'failed'})})`);
  assert.equal(row.querySelector('.download-actions').children[0].textContent,'重试');
});
test('batch transport failure keeps long diagnostic out of toast and in expandable details',async()=>{
  const ui=setup(async url=>{if(url==='/api/downloads/actions')throw Error('diagnostic '.repeat(500));return defaults(url)});
  ui.state.selectedDownloads.add('one');await ui.run("batchDownloadAction('start')");
  assert.ok(ui.$('#notice').textContent.length<100);
  const details=ui.$('#download-action-result').querySelector('details');assert.ok(details);
  assert.match(details.textContent,/diagnostic/);assert.equal(ui.$('#start-selected-downloads').disabled,false);
});

const searchPanel=ui=>ui.$('#global-search').parentNode.children.find(el=>el.id==='gsearch-panel');
async function search(ui,q){const input=ui.$('#global-search');input.value=q;await input.emit('input');for(const [id,t] of [...ui.timers])if(t.delay===260){ui.timers.delete(id);t.fn()}await flush()}
test('search cancels immediately on new input and late old results cannot replace latest literal query',async()=>{
  const requests=[],ui=setup((url,opts)=>{const d=defer();requests.push({url,opts,...d});return d.promise});await search(ui,'old');
  const input=ui.$('#global-search');input.value='中文 " * -';await input.emit('input');assert.equal(requests[0].opts.signal?.aborted,true);await search(ui,input.value);
  assert.equal(new URL(requests[1].url,'https://example.invalid').searchParams.get('q'),'中文 " * -');requests[1].resolve({results:[{kind:'chat',title:'latest'}]});await flush();requests[0].resolve({results:[{kind:'chat',title:'old'}]});await flush();assert.match(searchPanel(ui).textContent,/latest/);assert.doesNotMatch(searchPanel(ui).textContent,/old/);
});
test('search close, Escape and clear invalidate pending success/error without reopening panel',async()=>{
  for(const action of ['outside','escape','clear']){
    const pending=defer(),ui=setup(()=>pending.promise);await search(ui,'query');if(action==='outside')await ui.emit('click',{target:ui.$('#outside')});if(action==='escape')await ui.$('#global-search').emit('keydown',{key:'Escape'});if(action==='clear'){ui.$('#global-search').value='';await ui.$('#global-search').emit('input')}
    pending.resolve({results:[{kind:'chat',title:'stale'}]});await flush();assert.equal(searchPanel(ui).classList.contains('hidden'),true,action);
  }
  const pending=defer(),ui=setup(()=>pending.promise);await search(ui,'query');await ui.emit('click',{target:ui.$('#outside')});pending.reject(Error('late error'));await flush();assert.equal(searchPanel(ui).classList.contains('hidden'),true);
});
test('focus/Enter duplicates share the in-flight global query',async()=>{
  const pending=defer(),ui=setup(()=>pending.promise);await search(ui,'same');ui.$('#global-search').emit('focus');ui.$('#global-search').emit('keydown',{key:'Enter'});await flush();assert.equal(ui.calls.length,1);pending.resolve({results:[]});await flush();
});
test('search media/chat navigation uses result account/chat and loads visible data once',async()=>{
  for(const kind of ['media','chat']){
    const item={kind,account_id:'other',chat_id:42,title:'literal.jpg',sub:'target chat'},ui=setup(async url=>url.startsWith('/api/search?')?{results:[item]}:defaults(url));selected(ui);await search(ui,'literal');ui.calls.length=0;
    await searchPanel(ui).querySelector('.gsearch-item').click();await flush();assert.equal(ui.state.account,'other');assert.equal(ui.state.chat,42);assert.equal(ui.state.view,kind==='media'?'media':'conversation');
    const reads=ui.calls.filter(c=>c.url.includes(kind==='media'?'/media?':'/messages?'));assert.equal(reads.length,1);assert.match(reads[0].url,/\/accounts\/other\/chats\/42\//);assert.equal(ui.calls.some(c=>c.url.includes('/accounts/a/chats/1/')),false);
  }
});

test('hidden conversation and unrelated views send no new sync or local refresh; return resumes',async()=>{
  const ui=setup(async url=>defaults(url));selected(ui);
  for(const view of ['downloads','settings','devices']){ui.state.view=view;await ui.run("connectConversation({id:1})");await ui.run("refreshConversation('a',1)");}
  ui.state.view='conversation';ui.document.hidden=true;await ui.run("connectConversation({id:1})");await ui.run("refreshConversation('a',1)");assert.equal(ui.calls.length,0);
  ui.document.hidden=false;await ui.emit('visibilitychange');assert.ok(ui.calls.some(c=>c.url.includes('/media/sync')));
});
test('select chat loads only visible data once while initial sync is pending',async()=>{
  const ui=setup(async url=>defaults(url));ui.state.account='a';ui.run("selectChat({id:1,title:'one'})");await flush();
  assert.equal(ui.calls.filter(c=>c.url.includes('/messages?')).length,1);
  assert.equal(ui.calls.filter(c=>c.url.includes('/media?')).length,0);
  ui.run("go('media')");await flush();assert.equal(ui.calls.filter(c=>c.url.includes('/media?')).length,1);
});
test('bootstrap starts downloads without hidden device or directory enumeration',async()=>{
  const tree=defer(),ui=setup(async url=>url==='/api/download-directories'?tree.promise:defaults(url));
  const boot=ui.run('bootstrap()');await flush();assert.ok(ui.calls.some(c=>c.url==='/api/downloads'));
  assert.equal(ui.calls.filter(c=>['/api/devices','/api/download-directories'].includes(c.url)).length,0);
  tree.resolve(defaults('/api/download-directories'));await boot;
  ui.run("go('devices')");await flush();assert.equal(ui.calls.filter(c=>c.url==='/api/devices').length,1);
  ui.run('openDirectoryDialog()');await flush();assert.equal(ui.calls.filter(c=>c.url==='/api/download-directories').length,1);
});
test('global 5s poll never overlaps and hidden file tab does not read files',async()=>{
  let slow=false;const pending=defer(),ui=setup(async url=>slow&&url==='/api/health'?pending.promise:defaults(url));await ui.run('bootstrap()');ui.calls.length=0;
  ui.state.view='settings';ui.state.downloadView='files';slow=true;
  // Do not await callbacks: requests intentionally remain unresolved across ticks.
  for(let i=0;i<3;i++){for(const t of [...ui.timers.values()])if(t.delay===5000)t.fn();await flush()}
  assert.equal(ui.calls.filter(c=>c.url==='/api/health').length,1);
  assert.equal(ui.calls.filter(c=>c.url==='/api/download-files').length,0);
  pending.resolve({version:'fixture'});await flush();
});
test('downloads duplicate refresh is single flight and invalidated root response is ignored',async()=>{
  const requests=[],ui=setup(()=>{const d=defer();requests.push(d);return d.promise});ui.state.dirs.root='/old';
  const old=ui.run('loadDownloads()');ui.run('loadDownloads()');assert.equal(requests.length,1);
  ui.state.dirs.root='/new';const fresh=ui.run('loadDownloads(true)');assert.equal(requests.length,1,'do not overlap even a forced refresh');
  requests[0].resolve([{id:'old',status:'queued',target_path:'/old/x'}]);await flush();
  assert.equal(ui.state.downloads.some(t=>t.id==='old'),false);assert.equal(requests.length,2);
  requests[1].resolve([{id:'new',status:'queued',file_name:'new',target_path:'/new/x'}]);await Promise.all([old,fresh]);assert.equal(ui.state.downloads[0].id,'new');
});

test('unloaded or failed directory identity never exposes all roots; loading identity refilters cached tasks',async()=>{
  let fail=false;const tasks=[{id:'a',status:'queued',target_path:'/data/a',file_name:'a'},{id:'b',status:'queued',target_path:'/other/b',file_name:'b'}],ui=setup(async url=>{if(url==='/api/downloads')return tasks;if(fail)throw Error('unreadable root');return defaults(url)});
  await ui.run('loadDownloads()');assert.equal(ui.state.downloads.length,2);assert.equal(ui.run('visibleDownloads().length'),0);assert.equal(ui.run('directoryWriteBlocked()'),true);
  await ui.run('loadDownloadDirectories()');assert.equal(ui.$('#download-list').children.filter(el=>el.dataset.taskId).length,1);assert.equal(ui.$('#download-list').children[0].dataset.taskId,'a');
  fail=true;await ui.run('loadDownloadDirectories()');assert.equal(ui.run('visibleDownloads().length'),0);assert.equal(ui.run('directoryWriteBlocked()'),true);
});
test('same slow local read is coalesced; response after hiding does not redraw the hidden timeline',async()=>{
  const pending=defer(),ui=setup(()=>pending.promise);selected(ui);const first=ui.run('loadConversation()');ui.run('loadConversation()');assert.equal(ui.calls.length,1);ui.document.hidden=true;const created=ui.metrics.created;pending.resolve({items:messages(100),total:100000});await first;await flush();assert.equal(ui.metrics.created,created);
});
test('100000-message fixture stays paged and slow previous selection cannot overwrite the latest chat',async()=>{
  const data=messages(100000),pending=[],ui=setup((url)=>{if(url.includes('/messages?')){const d=defer(),q=new URL(url,'https://example.invalid').searchParams;pending.push({...d,url,payload:{items:data.slice(Number(q.get('offset')),Number(q.get('offset'))+Number(q.get('limit'))),total:data.length}});return d.promise}return Promise.resolve(defaults(url))});selected(ui);
  const old=ui.run('loadConversation()');ui.run("selectChat({id:2,title:'new'})");await flush();pending[1].resolve(pending[1].payload);await flush();assert.equal(ui.$('#conversation-timeline').children.length,100);assert.equal(ui.state.messageTotal,100000);const first=ui.$('#conversation-timeline').children[0];pending[0].resolve({items:[{id:-1,text:'old'}],total:1});await old;assert.equal(ui.$('#conversation-timeline').children[0],first);assert.equal(ui.state.messageTotal,100000);
  ui.$('#conversation-timeline').scrollTop=20;const created=ui.metrics.created;const again=ui.run('loadConversation()');pending[2].resolve(pending[2].payload);await again;assert.equal(ui.metrics.created,created);assert.equal(ui.$('#conversation-timeline').scrollTop,20);
  ui.state.messageOffset=100;const next=ui.run('loadConversation()');pending[3].resolve(pending[3].payload);await next;assert.equal(ui.state.messages[0].id,101);assert.equal(ui.state.messages.length,100);
});
test('account local chats start before slow connection and old account reads cannot overwrite new state',async()=>{
  const start=defer(),oldStatus=defer(),oldChats=defer(),ui=setup(async url=>{if(url==='/api/accounts/a/start')return start.promise;if(url==='/api/accounts/a/status')return oldStatus.promise;if(url.startsWith('/api/accounts/a/chats?'))return oldChats.promise;return defaults(url)});
  const account=ui.run("selectAccount('a')");await flush();assert.ok(ui.calls.some(c=>c.url.startsWith('/api/accounts/a/chats?')));const status=ui.run('refreshAccountState()');ui.run("selectAccount('b')");await flush();oldStatus.resolve({status:'error',error:'old error'});oldChats.resolve([{id:1,title:'old chat'}]);start.resolve({});await account;await status;await flush();assert.equal(ui.state.account,'b');assert.doesNotMatch(ui.$('#account-status').textContent,/a ·|old/);assert.doesNotMatch(ui.$('#chat-list').textContent,/old chat/);
});
test('switching chat clears old controls immediately; old media callback cannot select in the new chat',async()=>{
  const ui=setup(async url=>defaults(url));selected(ui);ui.state.messages=messages(1);ui.state.media=[media(1)];ui.run('renderConversation();renderMedia()');const cb=ui.$('#conversation-timeline').children[0].querySelector('input[type="checkbox"]');ui.run("selectChat({id:2,title:'next'})");
  assert.equal(ui.$('#conversation-timeline').children.some(el=>el.querySelector('input[type="checkbox"]')),false);cb.checked=true;await cb.emit('change');assert.equal(ui.calls.some(c=>c.url==='/api/accounts/a/chats/2/media/1/selection'),false);
});

test('already-connected selection and media navigation do not immediately reread the same page',async()=>{
  const ui=setup(async url=>url.includes('/media/sync')?{status:'connected',indexed:3,updated_at:'fixture'}:defaults(url));ui.state.account='a';ui.run("selectChat({id:1,title:'one'})");await flush();assert.equal(ui.calls.filter(c=>c.url.includes('/messages?')).length,1);
  ui.run("go('media')");await flush();assert.equal(ui.calls.filter(c=>c.url.includes('/media?')).length,1);
});
test('slow media and sync status reads stay coalesced through repeated visible resumes',async()=>{
  const pending=[],ui=setup(url=>{if(url.includes('/media?')||url.endsWith('/media/sync')){const d=defer();pending.push({url,...d});return d.promise}return Promise.resolve(defaults(url))});selected(ui);ui.state.view='media';ui.run('resumeConversation();resumeConversation();resumeConversation()');await flush();assert.equal(pending.filter(p=>p.url.includes('/media?')).length,1);assert.equal(pending.filter(p=>p.url.endsWith('/media/sync')).length,1);
  ui.document.hidden=true;const count=ui.metrics.created;for(const p of pending)p.resolve(p.url.includes('/media?')?{items:[media(1)],total:100000}:{status:'connected'});await flush();assert.equal(ui.metrics.created,count);
});
test('single media selection preserves both controls, locks pending input and ignores stale reads',async()=>{
  const write=defer(),read=defer(),ui=setup(url=>url.endsWith('/selection')?write.promise:read.promise);selected(ui);ui.state.messages=messages(1);ui.state.media=[media(1)];ui.run('renderConversation();renderMedia()');const bubble=ui.$('#conversation-timeline').children[0],cb=bubble.querySelector('input[type="checkbox"]'),tablecb=ui.$('#media-body').children[0].querySelector('input[type="checkbox"]');
  const stale=ui.run('loadConversation()');cb.checked=true;const saving=cb.emit('change');assert.equal(cb.disabled,true);await cb.emit('change');assert.equal(ui.calls.filter(c=>c.url.endsWith('/selection')).length,1);write.resolve({});await saving;read.resolve({items:messages(1),total:1});await stale;
  assert.equal(ui.state.messages[0].media.selected,true);assert.equal(cb.checked,true);assert.equal(tablecb.checked,true);assert.equal(ui.$('#conversation-timeline').children[0],bubble);assert.equal(cb.disabled,false);
});
test('failed visible batch is single-flight, keeps existing selections and exposes failure',async()=>{
  const pending=defer(),ui=setup(()=>pending.promise);selected(ui);ui.state.messages=messages(1);ui.run('renderConversation()');const save=ui.run('setVisible(true)');ui.run('setVisible(false)');assert.equal(ui.calls.length,1);assert.equal(ui.$('#select-visible').disabled,true);pending.reject(Error('offline'));await save;assert.equal(ui.state.messages[0].media.selected,false);assert.match(ui.$('#notice').textContent,/offline/);assert.equal(ui.$('#select-visible').disabled,false);
});
test('download action invalidates pre-mutation poll and reads fresh state without overlap',async()=>{
  const pending=[],ui=setup(url=>{if(url==='/api/downloads'){const d=defer();pending.push(d);return d.promise}return Promise.resolve({})});ui.state.dirs.root='/data';const old=ui.run('loadDownloads()');const action=ui.run("downloadAction('x','pause')");await flush();assert.equal(pending.length,1);pending[0].resolve([{id:'x',status:'running',target_path:'/data/x'}]);await flush();assert.equal(pending.length,2);assert.equal(ui.state.downloads.some(t=>t.status==='running'),false);pending[1].resolve([{id:'x',status:'paused',target_path:'/data/x'}]);await old;await action;assert.equal(ui.state.downloads[0].status,'paused');
});
test('file responses from another root are ignored and unchanged file polling preserves selection controls',async()=>{
  const pending=[],ui=setup(()=>{const d=defer();pending.push(d);return d.promise});ui.state.dirs.root='/old';const old=ui.run('loadDownloadFiles()');ui.state.dirs.root='/new';const current=ui.run('loadDownloadFiles()');pending[1].resolve([{path:'new',name:'new',size:1}]);await current;const first=ui.$('#download-file-list').children[0];pending[0].resolve([{path:'old',name:'old'}]);await old;assert.equal(ui.state.files[0].path,'new');
  const same=ui.run('loadDownloadFiles()');pending[2].resolve([{path:'new',name:'new',size:1}]);await same;assert.equal(ui.$('#download-file-list').children[0],first);
});

test('100 unchanged image messages allocate zero nodes and preserve controls and reading position',()=>{
  const ui=setup();selected(ui);ui.state.messages=messages(100);ui.state.messageTotal=100;ui.run('renderConversation()');const timeline=ui.$('#conversation-timeline'),first=timeline.children[0];timeline.scrollTop=20;const before={...ui.metrics};
  ui.state.messages=messages(100);ui.run('renderConversation()');assert.equal(timeline.children[0],first);assert.equal(timeline.scrollTop,20);assert.equal(ui.metrics.created-before.created,0);assert.equal(ui.metrics.moved-before.moved,0);assert.equal(ui.metrics.scrolled-before.scrolled,0);
});
test('changed message replaces only its ID; append follows bottom only when already there',()=>{
  const ui=setup();selected(ui);ui.state.messages=messages(3);ui.run('renderConversation()');const timeline=ui.$('#conversation-timeline'),before=[...timeline.children];timeline.scrollTop=20;
  ui.state.messages[1].text='changed';ui.run('renderConversation()');assert.equal(timeline.children[0],before[0]);assert.notEqual(timeline.children[1],before[1]);assert.equal(timeline.children[2],before[2]);assert.equal(timeline.scrollTop,20);
  timeline.scrollTop=9500;ui.state.messages.push({id:4,date:'2026-01-01',text:'new'});ui.run('renderConversation()');assert.equal(timeline.scrollTop,10000);
});
test('media refresh preserves unchanged row/thumbnail and replaces only changed media',()=>{
  const ui=setup();selected(ui);ui.state.media=[media(1),media(2)];ui.run('renderMedia()');const body=ui.$('#media-body'),before=[...body.children],created=ui.metrics.created;
  ui.state.media=[media(1),media(2)];ui.run('renderMedia()');assert.equal(body.children[0],before[0]);assert.equal(ui.metrics.created,created);
  ui.state.media[1].file_name='changed.jpg';ui.run('renderMedia()');assert.equal(body.children[0],before[0]);assert.notEqual(body.children[1],before[1]);
});
test('download state change replaces one row while progress preserves all other rows',async()=>{
  let tasks=[{id:'1',status:'running',file_name:'1.mp4',expected_size:100,downloaded_bytes:1},{id:'2',status:'paused',file_name:'2.jpg',expected_size:100,downloaded_bytes:0}];
  const ui=setup(async url=>url==='/api/download-directories'?defaults(url):structuredClone(tasks));for(const task of tasks)task.target_path='/data/'+task.id;await ui.run('loadDownloadDirectories();loadDownloads()');await flush();const list=ui.$('#download-list'),before=[...list.children];tasks[1].status='queued';tasks[0].downloaded_bytes=50;await ui.run('loadDownloads()');
  assert.equal(list.children[0],before[0]);assert.notEqual(list.children[1],before[1]);assert.equal(list.children[0].querySelector('.dl-pct').textContent,'50.0%');
});
test('file checkbox, select all and invert update in place without reallocating rows',async()=>{
  const ui=setup();ui.state.files=[{path:'one',name:'one',size:1},{path:'two',name:'two',size:2}];ui.run('renderDownloadFiles()');const list=ui.$('#download-file-list'),before=[...list.children],created=ui.metrics.created;const cb=before[0].querySelector('input[type="checkbox"]');cb.checked=true;await cb.emit('change');
  assert.equal(list.children[0],before[0]);assert.equal(ui.metrics.created,created);assert.ok(before[0].classList.contains('selected'));
  await ui.$('#select-all-files').click();assert.equal(list.children[1],before[1]);assert.equal(before[1].querySelector('input[type="checkbox"]').checked,true);
  await ui.$('#invert-file-selection').click();assert.equal(ui.state.selectedFiles.size,0);assert.equal(ui.metrics.created,created);assert.equal(before[0].querySelector('input[type="checkbox"]').checked,false);
});
test('visible media batch uses one atomic write then updates existing checkboxes without rereads',async()=>{
  const ui=setup(async()=>({updated:2}));selected(ui);ui.state.messages=messages(2);ui.state.media=[media(1),media(2)];ui.run('renderConversation();renderMedia()');const first=ui.$('#conversation-timeline').children[0],table=ui.$('#media-body').children[0];await ui.run('setVisible(true)');
  assert.equal(ui.calls.length,1);assert.equal(ui.calls[0].opts.method,'POST');assert.deepEqual(JSON.parse(ui.calls[0].opts.body),{selected:true,message_ids:[1,2]});assert.equal(ui.$('#conversation-timeline').children[0],first);assert.equal(ui.$('#media-body').children[0],table);assert.equal(first.querySelector('input[type="checkbox"]').checked,true);assert.equal(table.querySelector('input[type="checkbox"]').checked,true);
});

test('clicking current conversation navigation keeps the scheduled sync alive',async()=>{
 const ui=setup(async url=>defaults(url));selected(ui);
 ui.run("scheduleConversation('a',1,1,15000,true)");ui.run("go('conversation')");
 assert.ok([...ui.timers.values()].some(t=>t.delay===15000),'current navigation canceled sync');
 await ui.tick(15000);assert.ok(ui.calls.some(c=>c.url.includes('/media/sync')));
});

test('enqueue and batch mutations invalidate pre-mutation downloads without overlapping reads',async()=>{
 for(const action of ["batchDownloadAction('pause')","queueSelected()","deleteSelectedDownloads()"]){
  const old=defer();let reads=0;const task={id:'one',status:'paused',file_name:'one',target_path:'/data/one',expected_size:10};
  const ui=setup(async(url,opts)=>{if(url==='/api/downloads'){if(++reads===1)return old.promise;return []}if(opts.method==='POST')return {updated:1,failed:0,unchanged:0,results:[],created:0,existing:1,selected:1};return defaults(url)});
  selected(ui);ui.state.dirs.root='/data';ui.state.downloads=[task];ui.state.selectedDownloads.add('one');
  const poll=ui.run('loadDownloads()');const operation=ui.run(action);await flush();assert.equal(reads,1);
  old.resolve([task]);await Promise.all([poll,operation]);await flush();assert.equal(reads,2,action+' must refetch after mutation');assert.equal(ui.state.downloads.length,0,action+' resurrected old row');
 }
});

test('file deletion never resurrects a row from an in-flight pre-delete list',async()=>{
 const old=defer();let reads=0;const file={path:'one',name:'one',size:1};
 const ui=setup(async(url,opts)=>{if(opts.method==='DELETE')return {deleted:1};if(url==='/api/download-files'){if(++reads===1)return old.promise;return []}return defaults(url)});
 ui.state.dirs.root='/data';ui.state.files=[file];const poll=ui.run('loadDownloadFiles()');const operation=ui.run("deleteDownloadFiles(['one'])");await flush();assert.equal(reads,1);
 old.resolve([file]);await Promise.all([poll,operation]);await flush();assert.equal(reads,2);assert.equal(ui.state.files.length,0);
});

test('file deletion refreshes media flags after an in-flight old media page',async()=>{
 const old=defer();let reads=0;
 const ui=setup(async(url,opts)=>{if(opts.method==='DELETE')return {deleted:1};if(url.includes('/media?')){if(++reads===1)return old.promise;return {items:[{...media(1),downloaded:false}],total:1}}return defaults(url)});
 selected(ui);ui.state.view='media';ui.state.dirs.root='/data';const poll=ui.run('loadMedia()');const operation=ui.run("deleteDownloadFiles(['one'])");await flush();
 old.resolve({items:[{...media(1),downloaded:true}],total:1});await Promise.all([poll,operation]);await flush();assert.equal(reads,2);assert.equal(ui.state.media[0].downloaded,false);
});

test('ordinary refresh during a forced refresh joins the fresh barrier, never the old response',async()=>{
 for(const [load,field,view] of [['loadDownloadFiles','files','downloads'],['loadMedia','media','media'],['loadConversation','messages','conversation']]){
  const old=defer(),fresh=defer();let calls=0;
  const ui=setup(()=> (++calls===1?old:fresh).promise);selected(ui);ui.state.view=view;ui.state.dirs.root='/data';
  const initial=ui.run(load+'()'),forced=ui.run(load+'(true)'),ordinary=ui.run(load+'()');
  assert.equal(calls,1,load+' overlapped reads');
  old.resolve(field==='files'?[{path:'old',name:'old',size:1}]:{items:field==='media'?[media(1)]:messages(1),total:1});await flush();assert.equal(calls,2);
  fresh.resolve(field==='files'?[]:{items:[],total:0});await Promise.all([initial,forced,ordinary]);await flush();assert.equal(ui.state[field].length,0,load+' accepted old state after forced refresh');
 }
});

// ---- 1.3.0: download overview/filter/prioritize, selection bar, identity, shortcuts ----
test('1.3 download filter, search, server speed/ETA, prioritize and retry-failed',async()=>{
  const tasks=[{id:'r',status:'running',file_name:'run.mp4',target_path:'/data/r',expected_size:100,downloaded_bytes:10,speed_bps:2048,eta_seconds:30},{id:'q',status:'queued',file_name:'queue.mkv',target_path:'/data/q',expected_size:100,downloaded_bytes:0},{id:'f',status:'failed',file_name:'bad.zip',target_path:'/data/f',expected_size:100,downloaded_bytes:0}];
  const ui=setup(async url=>{if(url==='/api/downloads')return tasks;if(url==='/api/downloads/actions')return {updated:1,unchanged:0,failed:0,results:[]};return defaults(url)});ui.state.dirs.root='/data';
  await ui.run('loadDownloads()');
  assert.equal(ui.run('visibleDownloads().length'),3);
  assert.match(ui.$('#download-list').children[0].querySelector('.dl-speed').textContent,/2\.0 KiB\/s · 剩余 30 秒/);
  ui.run("setDownloadFilter('failed')");assert.deepEqual(ui.run('visibleDownloads().map(t=>t.id)'),['f']);
  ui.run("setDownloadFilter('active')");assert.deepEqual(ui.run('visibleDownloads().map(t=>t.id)'),['r','q']);
  ui.run("setDownloadFilter('all')");ui.state.downloadQuery='QUEUE';ui.run('renderDownloads()');assert.deepEqual(ui.run('visibleDownloads().map(t=>t.id)'),['q']);
  ui.state.downloadQuery='';ui.run('renderDownloads()');
  ui.state.selectedDownloads=new Set(['f','q']);await ui.run('prioritizeSelectedDownloads()');
  assert.deepEqual(JSON.parse(ui.calls.find(c=>c.opts.method==='POST').opts.body),{ids:['q','f'],action:'prioritize'},'keeps visible order');
  assert.match(ui.$('#retry-failed-downloads').textContent,/（1）/);
  ui.calls.length=0;await ui.run('retryFailedDownloads()');
  assert.deepEqual(JSON.parse(ui.calls.find(c=>c.opts.method==='POST').opts.body),{ids:['f'],action:'start'});
});
test('1.3 shift-click selects a contiguous range of visible tasks',async()=>{
  const tasks=['a','b','c','d'].map(id=>({id,status:'queued',file_name:id,target_path:'/data/'+id,expected_size:1,downloaded_bytes:0}));
  const ui=setup(async url=>url==='/api/downloads'?tasks:defaults(url));ui.state.dirs.root='/data';await ui.run('loadDownloads()');
  const box=i=>ui.$('#download-list').children[i].querySelector('input[type="checkbox"]');
  box(0).checked=true;box(0).onclick({shiftKey:false});box(0).onchange();
  box(2).checked=true;box(2).onclick({shiftKey:true});box(2).onchange();
  assert.deepEqual([...ui.state.selectedDownloads].sort(),['a','b','c']);
});
test('1.3 selection bar reports chat-wide selection and hides on chat switch',async()=>{
  const ui=setup(async url=>url.includes('/selection/summary')?{count:3,bytes:3*1048576}:defaults(url));selected(ui);
  await ui.run('loadSelectionSummary()');
  assert.equal(ui.$('#selection-bar').hidden,false);assert.match(ui.$('#selection-bar-text').textContent,/已选 3 个媒体 · 约 3\.0 MiB/);
  ui.run("selectChat({id:2,title:'two'})");assert.equal(ui.$('#selection-bar').hidden,true);
  assert.equal(ui.calls.some(c=>c.url.includes('/chats/2/selection/summary')),false,'summary is deferred, not fetched synchronously');
});
test('1.3 sidebar identity follows the logged-in account, never a fixed name',()=>{
  const html=fs.readFileSync(path.join(__dirname,'../internal/server/web/index.html'),'utf8');
  assert.equal(html.includes('DemoOwner'),false);assert.equal(html.includes('亮亮色'),false);
  const ui=setup();ui.run("renderNavUser({status:'authorized',display_name:'Alice Zhang',username:'alice',account_id:'a'})");
  assert.equal(ui.$('#nav-user-name').textContent,'Alice Zhang');assert.equal(ui.$('#nav-avatar').textContent,'A');assert.equal(ui.$('#nav-user-sub').textContent,'@alice');
  ui.run("renderNavUser({status:'awaiting_qr'})");assert.equal(ui.$('#nav-user-name').textContent,'未登录');
});
test('1.3 Ctrl+K focuses global search and confirmDialog falls back to native confirm',async()=>{
  const ui=setup();await ui.emit('keydown',{key:'k',ctrlKey:true,preventDefault(){}});
  assert.equal(ui.document.activeElement,ui.$('#global-search'));
  assert.equal(await ui.run("confirmDialog({message:'x'})"),true);
});

test('1.3.3 directory picker loads children lazily per level, supports breadcrumbs and cross-root preview without mutating',async()=>{
  const calls=[];
  const ui=setup(async(url,opts)=>{
    calls.push({url,method:opts?.method||'GET',body:opts?.body});
    if(url==='/api/download-directories')return {root:'/vol1/medialib',roots:['/vol2/downloads','/vol1/medialib'],selected:'other/短剧',directories:[]};
    if(url.startsWith('/api/download-directories/children?')){
      const p=new URLSearchParams(url.split('?')[1]);
      const root=p.get('root'),rel=p.get('path')||'';
      if(root==='/vol2/downloads')return {root,path:rel,writable:true,items:[{name:'clips',path:'clips',has_children:false,writable:true}]};
      if(rel==='other/短剧')return {root,path:rel,writable:true,items:[{name:'primary',path:'other/短剧/primary',has_children:false,writable:true}]};
      if(rel==='other')return {root,path:rel,writable:true,items:[{name:'01_日本',path:'other/01_日本',has_children:true,writable:true},{name:'短剧',path:'other/短剧',has_children:true,writable:true}]};
      return {root,path:'',writable:true,items:[{name:'movie',path:'movie',has_children:true,writable:true},{name:'other',path:'other',has_children:true,writable:true}]};
    }
    return defaults(url);
  });
  ui.run('openDirectoryDialog()');await flush();
  assert.equal(ui.$('#directory-children').children.length,1);
  assert.match(ui.$('#directory-breadcrumbs').textContent,/medialib.*other.*短剧/);
  // Clicking another root previews its folders without sending PUT
  const downloadsRootBtn=ui.$('#directory-roots').children[0];
  await downloadsRootBtn.click();await flush();
  assert.equal(calls.some(c=>c.method==='PUT'),false,'root click must preview without mutating');
  assert.match(ui.$('#directory-children').textContent,/clips/);
  // Filter narrows visible items
  ui.state.browse.filter='none';ui.run('renderDirectoryDialog()');
  assert.match(ui.$('#directory-children').textContent,/没有匹配/);
  // Confirming sends root + path in one PUT
  ui.state.browse.filter='';ui.state.browse.path='clips';
  await ui.run('useBrowseDirectory()');await flush();
  const put=calls.find(c=>c.method==='PUT');
  assert.ok(put);assert.deepEqual(JSON.parse(put.body),{root:'/vol2/downloads',path:'clips'});
});

test('1.3.4 directory read uses roots header, never mislabels failures as other-dir, auto-recovers on poll and hints completed tab',async()=>{
  let failDirs=true;
  const tasks=[{id:'done1',status:'completed',file_name:'ok.mp4',target_path:'/data/ok.mp4',expected_size:100,downloaded_bytes:100},{id:'other1',status:'completed',file_name:'old.mp4',target_path:'/unauthorized/old.mp4',expected_size:100,downloaded_bytes:100}];
  const ui=setup(async(url,opts)=>{
    if(url==='/api/downloads')return tasks;
    if(url==='/api/download-directories'){
      assert.equal(opts?.headers?.['X-Directory-Mode'],'roots');
      if(failDirs)throw Error('请求超时');
      return {root:'/data',roots:['/data','/extra'],selected:'sub',directories:[]};
    }
    return defaults(url);
  });
  ui.state.view='downloads';
  await ui.run('loadDownloads()');
  await ui.run('loadDownloadDirectories()');
  // Must stay fail-closed (0 visible tasks) while reporting directory read error, NOT "其他目录 2 个"
  assert.equal(ui.run('visibleDownloads().length'),0);
  assert.match(ui.$('#download-task-summary').textContent,/下载目录读取失败/);
  assert.doesNotMatch(ui.$('#download-task-summary').textContent,/其他.*目录/);
  assert.match(ui.$('#download-list').textContent,/下载目录读取失败/);
  // Auto-recovery via pollGlobal restores directory identity and shows helpful completed-tab hint
  failDirs=false;
  await ui.run('pollGlobal()');
  assert.equal(ui.state.dirs.root,'/data');
  assert.equal(ui.state.dirs.error,'');
  assert.match(ui.$('#download-list').textContent,/完成队列/);
  assert.match(ui.$('#download-task-summary').textContent,/其他根目录 1 个/);
});

test('1.4.0 PC Desktop shows all authorized roots with path labels, supports single/batch config dialog and record-only delete',async()=>{
  const posts=[];
  const tasks=[
    {id:'t1',status:'running',file_name:'movie.mp4',target_path:'/vol1/medialib/other/tpd/movie.mp4',expected_size:2000,downloaded_bytes:1000,speed_bps:500000,eta_seconds:2},
    {id:'t2',status:'completed',file_name:'old.mp4',target_path:'/vol2/downloads/clips/old.mp4',expected_size:1000,downloaded_bytes:1000}
  ];
  const ui=setup(async(url,opts)=>{
    if(opts?.method==='POST')posts.push({url,body:opts.body?JSON.parse(opts.body):null});
    if(url==='/api/downloads')return tasks;
    if(url==='/api/download-directories')return {root:'/vol1/medialib',roots:['/vol2/downloads','/vol1/medialib'],selected:'other/tpd',directories:[]};
    if(url.includes('/selection/summary?preview=1'))return {count:2,bytes:3000,items:[{message_id:1,file_name:'a.mp4',size:1000},{message_id:2,file_name:'b.mp4',size:2000}]};
    if(url.endsWith('/downloads')&&opts?.method==='POST')return {created:1,existing:0,selected:1};
    if(url==='/api/downloads/actions')return {updated:1};
    return defaults(url);
  });
  ui.state.account='a';ui.state.chat=9;ui.state.view='downloads';
  await ui.run('loadDownloadDirectories()');
  await ui.run('loadDownloads()');
  // Both authorized roots are visible under default 'all' scope
  assert.equal(ui.run('visibleDownloads().length'),1,'queue tab shows active running task');
  assert.match(ui.$('#download-list').children[0].textContent,/medialib \/ other\/tpd/);
  ui.run("setDownloadView('completed')");
  assert.equal(ui.run('visibleDownloads().length'),1,'completed tab shows task in second authorized root too');
  assert.match(ui.$('#download-list').children[0].textContent,/downloads \/ clips/);
  // Root filter narrows to one root
  ui.state.downloadRootFilter='/vol1/medialib';ui.run('renderDownloads()');
  assert.equal(ui.run('visibleDownloads().length'),0);
  ui.state.downloadRootFilter='all';ui.run('renderDownloads()');
  // Single download dialog opens and submits custom filename + options
  await ui.run("openSingleDownloadDialog({message_id:42,file_name:'raw.mp4',size:500,media_type:'video'})");
  assert.equal(ui.$('#new-download-dialog').open,true);
  ui.$('#nd-filename').value='custom.mp4';
  ui.$('#nd-start-now').checked=false;
  ui.$('#nd-prioritize').checked=true;
  ui.$('#nd-flat').checked=true;
  await ui.run('submitNewDownload()');
  const singlePost=posts.find(p=>p.url==='/api/accounts/a/chats/9/downloads');
  assert.ok(singlePost);
  assert.deepEqual(singlePost.body.message_ids,[42]);
  assert.equal(singlePost.body.file_name,'custom.mp4');
  assert.equal(singlePost.body.start_paused,true);
  assert.equal(singlePost.body.prioritize,true);
  assert.equal(singlePost.body.flat,true);
  // Batch download dialog opens with preview items
  await ui.run('openBatchDownloadDialog()');
  assert.equal(ui.$('#new-download-dialog').open,true);
  assert.match(ui.$('#nd-badge').textContent,/共 2 个文件/);
  // Record-only delete for completed task defaults delete_files to false
  await ui.run("deleteDownloadsByIDs(['t2'])");
  const delPost=posts.find(p=>p.url==='/api/downloads/actions');
  assert.deepEqual(delPost.body,{ids:['t2'],action:'delete',delete_files:false});

  // 2.0.1 right-click context menu renders status-aware items and supports multi-selection
  ui.run("setDownloadView('completed')");
  ui.run("openTaskContextMenu(state.downloads[1],{clientX:120,clientY:140})");
  assert.equal(ui.$('#xl-ctx-menu').classList.contains('hidden'),false);
  assert.match(ui.$('#xl-ctx-menu').textContent,/播放媒体.*下载到本地设备.*复制保存路径.*仅移除任务记录.*删除任务及本地文件/s);
  ui.run('closeTaskContextMenu()');
  assert.equal(ui.$('#xl-ctx-menu').classList.contains('hidden'),true);
});

test('2.0.2 media lazy scroll appends batches cleanly, shows exact 1/1 total when <=limit, and lazy-renders large download queues',async()=>{
  const allMedia=Array.from({length:120},(_,i)=>media(i+1));
  const ui=setup(async url=>{
    if(url.includes('/media?')){
      const q=new URL(url,'https://example.invalid').searchParams;
      const off=Number(q.get('offset')||0),lim=Number(q.get('limit')||50);
      return {items:allMedia.slice(off,off+lim),total:allMedia.length};
    }
    return defaults(url);
  });
  selected(ui);ui.state.view='media';
  await ui.run('loadMedia()');
  assert.equal(ui.state.media.length,50);
  assert.equal(ui.$('#next-page').disabled,false);
  assert.match(ui.$('#page-label').textContent,/已加载 1–50 \/ 共 120 项/);
  await ui.run('loadMoreMedia()');
  assert.equal(ui.state.media.length,100);
  assert.match(ui.$('#page-label').textContent,/已加载 1–100 \/ 共 120 项/);
  await ui.run('loadMoreMedia()');
  assert.equal(ui.state.media.length,120);
  assert.equal(ui.$('#next-page').disabled,true);
  assert.match(ui.$('#page-label').textContent,/已加载全部 120 项/);

  // Large download queue (>60) lazy renders first 60 rows and expands via loadMoreDownloads
  ui.state.dirs.root='/data';ui.state.dirs.roots=['/data'];
  ui.state.downloads=Array.from({length:130},(_,i)=>({id:`t${i}`,status:'queued',file_name:`f${i}.mp4`,target_path:`/data/f${i}.mp4`,expected_size:100,downloaded_bytes:0}));
  ui.run('renderDownloads()');
  assert.equal(ui.$('#download-list').children.length,60);
  assert.equal(ui.$('#download-lazy-bar').hidden,false);
  ui.run('loadMoreDownloads(false)');
  assert.equal(ui.$('#download-list').children.length,120);
  ui.run('loadMoreDownloads(true)');
  assert.equal(ui.$('#download-list').children.length,130);
  assert.equal(ui.$('#download-lazy-bar').hidden,true);
});

test('2.0.3 batch download defaults to current-page selected items when stale chat selections exist and allows switching or clearing stale',async()=>{
  const posts=[];
  const ui=setup(async(url,opts)=>{
    if(opts?.method==='POST')posts.push({url,body:opts.body?JSON.parse(opts.body):null});
    if(url==='/api/download-directories')return {root:'/vol1/medialib',roots:['/vol1/medialib'],selected:'other/tpd',directories:[]};
    if(url.includes('/selection/summary?preview=1'))return {count:197,bytes:3200000000,items:[{message_id:1,file_name:'old.jpg',size:80000}]};
    if(url.endsWith('/downloads')&&opts?.method==='POST')return {created:2,existing:0,selected:2};
    return defaults(url);
  });
  selected(ui);ui.state.view='media';
  ui.state.media=[
    {...media(2462),file_name:'hp1.mp4',size:1700000000,selected:true},
    {...media(2460),file_name:'hp2.mp4',size:1200000000,selected:true},
    {...media(2458),file_name:'other.mp4',size:900000000,selected:false}
  ];
  await ui.run('openBatchDownloadDialog()');
  assert.equal(ui.$('#nd-scope-banner').hidden,false,'stale selection banner must appear');
  assert.match(ui.$('#nd-badge').textContent,/共 2 个文件/);
  assert.match(ui.$('#nd-scope-hint').textContent,/195 个/);
  await ui.run('submitNewDownload()');
  const dlPost=posts.find(p=>p.url.endsWith('/downloads'));
  assert.deepEqual(dlPost.body.message_ids,[2462,2460],'must only enqueue the 2 visible selected files by default');
  assert.equal(dlPost.body.clear_selection,true);
});

test('2.0.4 mobile H5 chat back-stack, filter drawer toggle and touch bottom-sheet menu work dynamically',async()=>{
  const ui=setup(async url=>defaults(url));
  selected(ui);
  // Selecting chat activates mobile-chat-open and back button closes it
  ui.run("selectChat({id:1,title:'one'})");
  assert.equal(ui.$('.conv').classList.contains('mobile-chat-open'),true);
  ui.$('#mobile-chat-back').onclick();
  assert.equal(ui.$('.conv').classList.contains('mobile-chat-open'),false);
  // Mobile media filter drawer toggles open/closed
  ui.$('#media-filter-toggle').onclick();
  assert.equal(ui.$('#media-filters').classList.contains('filters-open'),true);
  ui.$('#media-filter-toggle').onclick();
  assert.equal(ui.$('#media-filters').classList.contains('filters-open'),false);
  // Touch bottom-sheet context menu activates backdrop on narrow viewport
  ui.state.dirs.root='/data';ui.state.dirs.roots=['/data'];
  ui.state.downloads=[{id:'t1',status:'completed',file_name:'clip.mp4',target_path:'/data/clip.mp4',expected_size:100,downloaded_bytes:100}];
  ui.run('globalThis.innerWidth=390;openTaskContextMenu(state.downloads[0],{clientX:100,clientY:200})');
  assert.equal(ui.$('#xl-ctx-backdrop').classList.contains('hidden'),false);
  assert.equal(ui.$('#xl-ctx-menu').classList.contains('hidden'),false);
  ui.run('closeTaskContextMenu()');
  assert.equal(ui.$('#xl-ctx-backdrop').classList.contains('hidden'),true);

  // 2.0.5 mobile downloads filter drawer, compact k-badge formatting, and media floating selection bar
  ui.$('#mobile-dl-filter-toggle').onclick();
  assert.equal(ui.$('#view-downloads').classList.contains('dl-tools-open'),true);
  assert.equal(ui.run('fmtCount(2134)'),'2.1k');
  ui.state.view='media';
  ui.state.media=[{...media(10),selected:true,size:1048576}];
  ui.run('renderMediaSummary()');
  assert.equal(ui.$('#media-selection-bar').hidden,false);
  assert.match(ui.$('#media-selection-bar-text').textContent,/已选 1 个媒体/);
});
