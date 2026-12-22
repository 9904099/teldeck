const {test}=require('node:test');
const assert=require('node:assert/strict');
const {setup}=require('./proxy_ui_helpers.cjs');
test('saved/inactive proxies never display connected; real states map to buttons',()=>{
  const {run}=setup(async()=>[]);
  assert.equal(run("proxyButtonState({active:false,state:'connected'}).text"),'未连接 · 连接');
  assert.equal(run("proxyButtonState({active:false,state:'error'}).text"),'连接失败 · 重试');
  for(const [state,text] of [['connected','已连接 · 断开'],['connecting','连接中 · 断开'],['error','连接失败 · 重试'],['disconnected','未连接 · 连接']]){
    assert.equal(run(`proxyButtonState({active:true,state:'${state}'}).text`),text);
  }
});
test('adding saves and renders separate rows without connecting or retaining URL',async()=>{
  const calls=[];let items=[{id:'p1',label:'one',address:'socks5://127.0.0.1:1',active:true,state:'connected'}];
  const ui=setup(async(url,opts)=>{calls.push({url,opts});if(opts?.method){items.push({id:'p2',label:'two',address:'http://127.0.0.1:2',active:false,state:'disconnected'});return items[1]}return {items}});
  ui.$('#proxy-edit-url').value='http://test-user:test-pass@127.0.0.1:2';ui.$('#proxy-label').value='two';
  await ui.$('#proxy-form').onsubmit({preventDefault(){},currentTarget:ui.$('#proxy-form')});
  assert.equal(calls.filter(c=>c.opts?.method).length,1);assert.equal(calls[0].url,'/api/proxies');
  assert.equal(ui.$('#proxy-list').children.length,2);assert.equal(ui.$('#proxy-edit-url').value,'');
  assert.equal(ui.$('#proxy-list').children[1].children[1].text,'未连接 · 连接');
  assert.equal(JSON.stringify(ui.$('#proxy-list')).includes('test-pass'),false);
});
test('switch sends selected proxy id, then reads actual status',async()=>{
  const calls=[];const ui=setup(async(url,opts)=>{calls.push(url);return opts?.method?{}:{items:[{id:'p2',active:true,state:'connecting'}]}});
  await ui.run("connectProxy('p2')");
  assert.deepEqual(calls,['/api/proxies/p2/connect','/api/proxies']);
  assert.equal(ui.$('#proxy-list').children[0].children[1].text,'连接中 · 断开');
});
test('connected button is enabled and calls disconnect then becomes connect',async()=>{
  const calls=[];let active=true;
  const ui=setup(async(url,opts)=>{calls.push(url);if(opts?.method){active=false;return {}}return {items:[{id:'p1',active,state:active?'connected':'disconnected'}]}});
  await ui.run('loadProxies()');const button=ui.$('#proxy-list').children[0].children[1];
  assert.equal(button.disabled,false);assert.equal(button.text,'已连接 · 断开');await button.onclick();
  assert.ok(calls.includes('/api/proxies/p1/disconnect'));
  assert.equal(ui.$('#proxy-list').children[0].children[1].text,'未连接 · 连接');
});
test('stale generations cannot replace new application status and failures clear connected state',async()=>{
  const pending=[];const ui=setup(()=>new Promise((resolve,reject)=>pending.push({resolve,reject})));
  const old=ui.run('loadProxies()');ui.run('proxyRequest++');const latest=ui.run('loadProxies()');
  pending[1].resolve({items:[{id:'new',label:'second',active:true,state:'connected'}]});await latest;
  pending[0].resolve({items:[{id:'old',label:'primary',active:true,state:'connected'}]});await old;
  assert.equal(ui.run('proxyItems[0].id'),'new');
  const failed=ui.run('loadProxies()');pending[2].reject(new Error('offline'));await failed;
  assert.equal(ui.run('proxyItems.length'),0);assert.match(ui.$('#proxy-list').children[0].text,/读取失败/);
});
test('duplicate clicks issue only one connection request',async()=>{
  let resolve,count=0;const ui=setup(async(url,opts)=>{if(opts?.method){count++;await new Promise(r=>resolve=r);return {}}return []});
  const first=ui.run("connectProxy('p1')");await ui.run("connectProxy('p2')");assert.equal(count,1);resolve();await first;
});
test('slow polling stays single-flight and unchanged rows keep their buttons',async()=>{
  let resolve,count=0;const items=[{id:'p1',active:true,state:'connected'}];
  const ui=setup(()=>{count++;return new Promise(r=>resolve=r)});
  const first=ui.run('loadProxies()');
  await ui.run('loadProxies()');await ui.run('loadProxies()');assert.equal(count,1);
  resolve({items});await first;
  const button=ui.$('#proxy-list').children[0].children[1];
  const next=ui.run('loadProxies()');resolve({items});await next;
  assert.equal(ui.$('#proxy-list').children[0].children[1],button);
});

test('probe timestamp alone never replaces a connection button',async()=>{
  let checked=1;const ui=setup(async()=>({items:[{id:'p1',label:'fixture',address:'socks5://localhost:1',active:true,state:'connected',checked_at:String(checked++)}]}));
  await ui.run('loadProxies()');const button=ui.$('#proxy-list').children[0].children[1];
  await ui.run('loadProxies()');assert.equal(ui.$('#proxy-list').children[0].children[1],button);
});

test('1.3 proxy rows expose test/edit/delete, probe latency and direct route state',async()=>{
  const calls=[];const ui=setup(async(url,opts)=>{calls.push({url,method:opts?.method});return {items:[{id:'p1',label:'one',address:'socks5://127.0.0.1:1',active:true,state:'enabled',probe:{ok:true,latency_ms:42}}],state:'enabled',direct_probe:{ok:false,error:'timeout'}}});
  await ui.run('loadProxies()');
  const row=ui.$('#proxy-list').children[0];
  assert.equal(row.children[1].text,'已启用（未验证） · 断开');
  assert.deepEqual(row.children[2].children.map(b=>b.text),['测速','编辑','删除']);
  assert.equal(row.children[2].children[2].disabled,true,'active proxy cannot be deleted');
  assert.equal(row.children[0].children[2].text,'延迟 42 ms');
  assert.match(ui.$('#proxy-direct-meta').textContent,/测速失败：连接超时/);
  assert.equal(ui.$('#proxy-direct-use').disabled,false);assert.equal(ui.$('#proxy-direct-use').textContent,'使用直连');
  await ui.run("testProxy('p1')");
  assert.deepEqual(calls.map(c=>c.url),['/api/proxies','/api/proxies/p1/test','/api/proxies']);assert.equal(calls[1].method,'POST');
});
test('1.3 direct route shows in use; editing sends PUT and keeps the stored address when blank',async()=>{
  const calls=[];const ui=setup(async(url,opts)=>{calls.push({url,opts});return opts?.method?{}:{items:[{id:'p1',label:'one',address:'socks5://127.0.0.1:1',active:false,state:'disconnected'}],state:'direct'}});
  await ui.run('loadProxies()');assert.equal(ui.$('#proxy-direct-use').disabled,true);assert.equal(ui.$('#proxy-direct-use').textContent,'当前使用中');
  ui.run("beginProxyEdit({id:'p1',label:'one',address:'socks5://127.0.0.1:1'})");ui.$('#proxy-label').value='renamed';
  await ui.$('#proxy-form').onsubmit({preventDefault(){},currentTarget:ui.$('#proxy-form')});
  const put=calls.find(c=>c.opts?.method==='PUT');assert.equal(put.url,'/api/proxies/p1');assert.deepEqual(JSON.parse(put.opts.body),{label:'renamed',proxy_url:''});
  assert.equal(ui.run('proxyEditing'),'');
});
