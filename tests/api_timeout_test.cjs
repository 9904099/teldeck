const test=require('node:test');const assert=require('node:assert/strict');const fs=require('node:fs');const vm=require('node:vm');
const source=fs.readFileSync('internal/server/web/app.js','utf8');const snippet=source.slice(source.indexOf('async function api('),source.indexOf('const localReads='));
function setup(fetch){const timers=[];const cleared=[];const c=vm.createContext({fetch,csrfToken:'fixture',AbortController,setTimeout(fn,ms){const id={fn,ms};timers.push(id);return id},clearTimeout(id){cleared.push(id)},location:{replace(){}}});vm.runInContext(snippet,c);return{run:s=>vm.runInContext(s,c),timers,cleared,c}}
const ok=()=>({status:200,ok:true,headers:{get:()=> 'application/json'},json:async()=>({ok:true})});
test('GET has a bounded timeout that aborts and releases its timer',async()=>{
 let signal;const ui=setup((_,opts)=>{signal=opts.signal;return new Promise((resolve,reject)=>{if(signal)signal.addEventListener('abort',()=>reject(new Error('read timed out')),{once:true})})});
 const result=ui.run("api('/api/downloads')");assert.equal(ui.timers.length,1,'GET timeout missing');assert.equal(ui.timers[0].ms,10000);const rejected=assert.rejects(result,/timed out/);ui.timers[0].fn();await rejected;assert.equal(signal.aborted,true);assert.equal(ui.cleared.length,1);
});
test('GET respects caller cancellation; successful reads remove timer',async()=>{
 const aborter=new AbortController();let signal;const ui=setup(async(_,opts)=>{signal=opts.signal;return ok()});ui.c.aborter=aborter;
 await ui.run("api('/api/search',{signal:aborter.signal})");assert.equal(ui.cleared.length,1);assert.equal(signal.aborted,false);
 const canceled=new AbortController();canceled.abort();ui.c.aborter=canceled;await ui.run("api('/api/search',{signal:aborter.signal})");assert.equal(signal.aborted,true);
});
test('mutation requests are not silently aborted by read timeout',async()=>{
 const ui=setup(async()=>ok());await ui.run("api('/api/downloads/actions',{method:'POST',body:'{}'})");assert.equal(ui.timers.length,0);
});
