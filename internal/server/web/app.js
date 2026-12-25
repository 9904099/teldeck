const state={account:null,chat:null,chatTitle:'',topic:0,media:[],messages:[],downloads:[],downloadSignature:null,selectedDownloads:new Set(),files:[],selectedFiles:new Set(),offset:0,limit:50,total:0,mediaAppending:false,downloadRenderLimit:60,messageOffset:0,messageLimit:100,messageTotal:0,view:'conversation',downloadView:'queue',downloadRootFilter:'all',downloadSort:'default',speedHistory:[],lastOverview:null,downloadSettings:null,newDownload:null,connectionStatus:'idle',connectionRetry:0,selection:0,topicRequest:0,mediaRequest:0,messageRequest:0,previewRequest:0,previewContext:null,sort:'date',sortDir:'desc',dirs:{root:'',roots:[],directories:[],selected:'',error:''},browse:{root:'',path:''}};
const $=s=>document.querySelector(s);const enc=encodeURIComponent;
let csrfToken='';
const conversationClient=globalThis.crypto?.randomUUID?.()||`${Date.now()}-${Math.random().toString(36).slice(2)}`;
function notice(message,error=false){const el=$('#notice');const text=String(message??'');el.textContent=text.length>180?text.slice(0,179)+'…':text;el.className='show'+(error?' error':'');clearTimeout(notice.timer);notice.timer=setTimeout(()=>el.className='',5000)}
async function api(path,options={}){
  const method=options.method||'GET',headers={'Content-Type':'application/json',...(options.headers||{})};
  if(!['GET','HEAD','OPTIONS'].includes(method)&&csrfToken)headers['X-CSRF-Token']=csrfToken;
  let timedOut=false;
  const controller=method==='GET'?new AbortController():null,abort=()=>controller?.abort();
  const timeout=controller?setTimeout(()=>{timedOut=true;abort()},10000):null;
  if(controller&&options.signal){if(options.signal.aborted)abort();else options.signal.addEventListener('abort',abort,{once:true})}
  try{const response=await fetch(path,{...options,headers,...(controller?{signal:controller.signal}:{})});if(response.status===401){location.replace('/login.html');throw new Error('应用登录已失效')}if(response.status===204)return null;const type=response.headers.get('content-type')||'';const data=type.includes('json')?await response.json():await response.text();if(!response.ok)throw new Error(data.error||data||`HTTP ${response.status}`);return data}
  catch(e){if(timedOut&&(!e?.message||/signal is aborted|aborted/i.test(e.message)))throw new Error('请求超时，服务繁忙或稍后将自动重试 (request timed out)');throw e}
  finally{if(timeout)clearTimeout(timeout);if(controller&&options.signal)options.signal.removeEventListener('abort',abort)}
}
const localReads=new Map();
function readLocal(path,force=false){
  const key=JSON.stringify([state.selection,state.dirs.root,path]),previous=localReads.get(key);
  if(previous&&((!force&&!previous.stale)||previous.refreshWaiting))return previous;
  // Publish the entire wait-then-refetch barrier. Later ordinary reads must not
  // rejoin the old snapshot and supersede the request expecting fresh data.
  let pending;
  const start=()=>{if(pending)pending.refreshWaiting=false;return api(path)};
  pending=(previous?previous.catch(()=>{}).then(start):start()).finally(()=>{if(localReads.get(key)===pending)localReads.delete(key)});
  pending.refreshWaiting=!!previous;localReads.set(key,pending);return pending;
}
function fmtBytes(n){if(!Number.isFinite(n))return '-';const u=['B','KiB','MiB','GiB','TiB'];let i=0;while(n>=1024&&i<u.length-1){n/=1024;i++}return `${n.toFixed(i?1:0)} ${u[i]}`}
function fmtSpeed(bps){return bps>0?fmtBytes(bps)+'/s':'0 B/s'}
function fmtEta(seconds){if(!Number.isFinite(seconds)||seconds<=0)return '';if(seconds<60)return `${Math.ceil(seconds)} 秒`;if(seconds<3600)return `${Math.floor(seconds/60)} 分 ${Math.ceil(seconds%60)} 秒`;const h=Math.floor(seconds/3600);return h>=48?`${Math.round(h/24)} 天`:`${h} 小时 ${Math.round(seconds%3600/60)} 分`}
// Themed confirmation dialog. Supports an optional checkbox (e.g. desktop-style
// "also delete local files") and falls back to native confirm() in text-only tests.
function confirmDialog({title='确认操作',message='',items=[],okText='确定',danger=true,checkbox=null}={}){
  const dialog=$('#confirm-dialog'),ok=dialog?.querySelector?.('#confirm-ok'),cancel=dialog?.querySelector?.('#confirm-cancel');
  if(!dialog||!ok||!cancel||typeof dialog.showModal!=='function'){
    const accepted=confirm(message);
    return Promise.resolve(checkbox?{confirmed:accepted,checked:!!checkbox.checked}:accepted);
  }
  $('#confirm-title').textContent=title;$('#confirm-message').textContent=message;
  const checkWrap=$('#confirm-check-wrap'),checkBox=$('#confirm-check'),checkLabel=$('#confirm-check-label');
  if(checkWrap&&checkBox&&checkLabel){
    if(checkbox){checkWrap.hidden=false;checkBox.checked=!!checkbox.checked;checkLabel.textContent=checkbox.label||''}
    else{checkWrap.hidden=true;checkBox.checked=false;checkLabel.textContent=''}
  }
  const list=$('#confirm-items');list.replaceChildren();const shown=items.slice(0,8);for(const item of shown)list.append(node('li',item));if(items.length>shown.length)list.append(node('li',`…另有 ${items.length-shown.length} 项`,'muted'));list.hidden=!items.length;
  ok.textContent=okText;ok.className=`btn ${danger?'danger':'primary'}`;
  return new Promise(resolve=>{let done=false;const finish=value=>{if(done)return;done=true;ok.onclick=cancel.onclick=dialog.oncancel=dialog.onclose=null;if(dialog.open)dialog.close();resolve(checkbox?{confirmed:value,checked:!!checkBox?.checked}:value)};ok.onclick=()=>finish(true);cancel.onclick=()=>finish(false);dialog.oncancel=e=>{e.preventDefault();finish(false)};dialog.onclose=()=>finish(false);dialog.showModal();cancel.focus()});
}
function node(tag,text,cls){const el=document.createElement(tag);if(text!==undefined)el.textContent=text;if(cls)el.className=cls;return el}
function mediaURL(media,thumbnail=false){const suffix=thumbnail?'?thumbnail=true':'';return `/api/accounts/${enc(media.account_id||state.account)}/chats/${media.chat_id??state.chat}/media/${media.message_id}/content${suffix}`}
function mediaVisualKind(media){if((media.mime_type||'').startsWith('image/')||['photo','sticker'].includes(media.media_type))return'image';if((media.mime_type||'').startsWith('video/')||['video','round_video','gif'].includes(media.media_type))return'video';return''}
function releasePreviewContent(){const video=$('#preview-content video');if(video){video.pause();video.removeAttribute('src');video.load()}$('#preview-content').replaceChildren()}
function renderPreviewControls(){const context=state.previewContext;$('#preview-previous').disabled=!context?.previous;$('#preview-next').disabled=!context?.next;$('#preview-scope').textContent=context?'当前对话全部缩略图':'当前媒体'}
function renderPreviewMedia(media){releasePreviewContent();const content=$('#preview-content');$('#preview-title').textContent=media.file_name;const full=mediaURL(media),thumb=mediaURL(media,true),kind=mediaVisualKind(media);if(kind==='image'){const image=document.createElement('img');image.src=full;image.alt=media.file_name;content.append(image)}else if(kind==='video'){const video=document.createElement('video');video.src=full;video.poster=thumb;video.controls=true;video.preload='metadata';content.append(video)}else return false;return true}
async function previewMedia(media){if(!renderPreviewMedia(media))return;const dialog=$('#media-preview'),request=++state.previewRequest,account=media.account_id||state.account,chat=media.chat_id??state.chat;state.previewContext={current:media,previous:null,next:null};renderPreviewControls();if(!dialog.open)dialog.showModal();try{const context=await api(`/api/accounts/${enc(account)}/chats/${chat}/media/${media.message_id}/preview-context`);if(request!==state.previewRequest||!dialog.open)return;state.previewContext=context;renderPreviewControls()}catch(e){if(request===state.previewRequest)notice(e.message,true)}}
function navigatePreview(direction){const media=state.previewContext?.[direction];if(media)previewMedia(media)}
function closeMediaPreview(){state.previewRequest++;state.previewContext=null;releasePreviewContent();const dialog=$('#media-preview');if(dialog.open)dialog.close()}
// Viewport-aware thumbnail lazy loader with bounded concurrency (4 in flight)
// so fast scrolling across thousands of media rows never floods Telegram MTProto.
const thumbPending=[];let thumbActive=0;const THUMB_MAX_CONCURRENT=4;
function drainThumbQueue(){
  while(thumbActive<THUMB_MAX_CONCURRENT&&thumbPending.length){
    const entry=thumbPending.shift();
    if(!entry||entry.img.src||!entry.url)continue;
    if(entry.img.isConnected===false)continue;
    thumbActive++;
    const finish=(ok)=>{thumbActive=Math.max(0,thumbActive-1);entry.btn.classList?.remove('thumb-loading');if(ok)entry.btn.classList?.add('thumb-loaded');else entry.btn.classList?.add('preview-unavailable');drainThumbQueue()};
    entry.img.onload=()=>finish(true);
    entry.img.onerror=()=>finish(false);
    entry.img.src=entry.url;
  }
}
const thumbObserver=typeof IntersectionObserver==='function'?new IntersectionObserver(entries=>{
  for(const ent of entries){
    if(!ent.isIntersecting)continue;
    const img=ent.target;thumbObserver.unobserve(img);
    if(img._thumbEntry){thumbPending.push(img._thumbEntry);img._thumbEntry=null;drainThumbQueue()}
  }
},{rootMargin:'240px 0px'}):null;
function mediaThumbnail(media){const kind=mediaVisualKind(media);if(!kind)return null;const button=node('button','',`media-thumbnail ${kind}`);button.type='button';button.title=`预览 ${media.file_name}`;const image=document.createElement('img');const url=mediaURL(media,true);image.alt=kind==='video'?'视频封面':media.file_name;image.loading='lazy';image.decoding='async';if(thumbObserver){button.classList.add('thumb-loading');image._thumbEntry={img:image,btn:button,url};thumbObserver.observe(image)}else{image.src=url;image.onerror=()=>button.classList.add('preview-unavailable')}button.append(image);if(kind==='video')button.append(node('span','▶','play-icon'));button.onclick=e=>{e.preventDefault();e.stopPropagation();previewMedia(media)};return button}
function setHealth(text,ok){const el=$('#health');if(!el)return;el.textContent='';const dot=document.createElement('i');const mobile=(globalThis.innerWidth||1280)<=640;const compact=mobile&&ok?text.replace(/^运行中\s*·\s*/,''):text;el.append(dot,document.createTextNode(' '+compact));el.className=ok?'conn':'conn off';el.title=text}
async function health(){try{const h=await api('/api/health');setHealth(`运行中 · ${h.version}`,true)}catch(e){setHealth('服务不可用',false)}}
function savedAccount(){try{return localStorage.getItem('td-account')||''}catch(e){return ''}}
function rememberAccount(id){try{id?localStorage.setItem('td-account',id):localStorage.removeItem('td-account')}catch(e){}}
async function loadAccounts(){try{const accounts=await api('/api/accounts');const list=$('#account-list');list.replaceChildren();if(!accounts.length)list.append(node('div','无需申请 API 凭据，点击下方「一键扫码 / 手机号登录」即可直接登录。','empty'));for(const a of accounts){const row=node('div','',`list-item${state.account===a.id?' active':''}`);row.append(node('strong',a.label||a.id),node('span',a.custom_api?`${a.id} · 自定义 API`:`${a.id} · 内置默认凭据`,'meta'));row.onclick=()=>selectAccount(a.id);list.append(row)}const saved=savedAccount();if(!state.account&&saved&&accounts.some(a=>a.id===saved))selectAccount(saved)}catch(e){notice(e.message,true)}}
async function selectAccount(id){rememberAccount(id);state.accountGeneration=(state.accountGeneration||0)+1;const generation=state.accountGeneration;clearTimeout(conversationTimer);state.selection++;state.connectionRetry=0;state.account=id;state.chat=null;state.offset=0;setConversationStatus('idle');clearChatData();loadAccounts();loadChats();try{await api(`/api/accounts/${enc(id)}/start`,{method:'POST'});if(generation!==state.accountGeneration||id!==state.account)return;await refreshAccountState()}catch(e){if(generation===state.accountGeneration&&id===state.account)notice(e.message,true)}}
async function loadDevices(){try{const devices=await api('/api/devices');state.devices=devices||[];const list=$('#device-list');list.replaceChildren();if(!devices.length)list.append(node('div','暂无已配对终端，点击右上角生成配对码。','empty'));for(const device of devices){const seen=new Date(device.last_seen).getTime();const online=Number.isFinite(seen)&&Date.now()-seen<5*60*1000;const card=node('div','','dev-card');const hd=node('div','','hd');hd.append(node('div',(device.name||'?').trim().slice(0,2),'avatar a5'));const who=node('div');who.append(node('div',device.name,'nm'),node('div',`${device.account_id||'-'} · Telegram ${device.telegram_user_id||'-'}`,'sub'));hd.append(who,node('span','',`status-dot ${online?'on':'off'}`));const dl=document.createElement('dl');dl.style.margin='0';dl.append(kvRow('状态',online?'在线':'离线'),kvRow('最后心跳',device.last_seen?new Date(device.last_seen).toLocaleString():'-'),kvRow('设备 ID',String(device.id||'-')));const ops=node('div','','ops');const revoke=node('button','解除配对','btn sm danger');revoke.type='button';revoke.onclick=()=>revokeDevice(device.id,device.name);ops.append(revoke);card.append(hd,dl,ops);list.append(card)}updateNavCounts()}catch(e){notice(e.message,true)}}
async function createDevicePairing(){if(!state.account)return notice('请先选择已登录的 Telegram 账号',true);try{const pairing=await api('/api/device-pairings',{method:'POST',body:JSON.stringify({account_id:state.account})});const panel=$('#device-pairing-code');panel.textContent=`服务器地址 ${location.origin} · 配对码 ${pairing.code} · ${new Date(pairing.expires_at).toLocaleTimeString()} 前有效`;panel.classList.remove('hidden')}catch(e){notice(e.message,true)}}
async function revokeDevice(id,name){if(!await confirmDialog({title:'解除配对',message:`确定撤销“${name}”的远程下载权限吗？`,okText:'解除配对'}))return;try{await api(`/api/devices/${enc(id)}`,{method:'DELETE'});notice(`已撤销 ${name}`);await loadDevices()}catch(e){notice(e.message,true)}}
let qrPollTimer=0;
async function refreshAccountState(){if(!state.account)return;const account=state.account,generation=state.accountGeneration;try{const s=await api(`/api/accounts/${enc(account)}/status`);if(account!==state.account||generation!==state.accountGeneration)return;$('#account-status').textContent=`${state.account} · ${s.status}`;$('#account-status').className=`pill ${s.status==='authorized'?'':'muted'}`;const qr=$('#qr-panel');const code=$('#code-form');const pass=$('#password-form');qr.classList.toggle('hidden',!['waiting_scan'].includes(s.status));code.classList.toggle('hidden',s.status!=='code_required');pass.classList.toggle('hidden',s.status!=='password_required');if(s.status==='awaiting_qr'||s.status==='error'){qr.classList.remove('hidden');$('#qr-image').removeAttribute('src');$('#qr-expiry').textContent=s.error||'点击刷新二维码开始扫码登录'}else if(s.qr_url){$('#qr-image').src=`/api/accounts/${enc(account)}/qr.png?t=${Date.now()}`;$('#qr-expiry').textContent=`二维码过期时间：${new Date(s.qr_expires).toLocaleTimeString()}`}else if(s.status==='waiting_scan'){$('#qr-image').removeAttribute('src');$('#qr-expiry').textContent='正在连接 Telegram 生成登录二维码…'}if(s.status==='authorized'&&s.display_name)$('#account-status').textContent=`${s.display_name} · 已登录`;renderNavUser(s);clearTimeout(qrPollTimer);if(s.status==='waiting_scan'&&!document.hidden&&state.view==='settings'){qrPollTimer=setTimeout(()=>refreshAccountState(),1500)}}catch(e){if(account===state.account&&generation===state.accountGeneration)notice(e.message,true)}}
async function startQR(){const target=state.account||'primary';try{if(!state.account){state.account=target;rememberAccount(target)}await api(`/api/accounts/${enc(target)}/qr`,{method:'POST'});await loadAccounts();await refreshAccountState()}catch(e){notice(e.message,true)}}
let chatRequest=0;
async function loadChats(){if(!state.account)return;const account=state.account,request=++chatRequest,p=new URLSearchParams();if($('#chat-search').value)p.set('q',$('#chat-search').value);if($('#chat-kind').value)p.set('kind',$('#chat-kind').value);if($('#chat-archive').value)p.set('archived',$('#chat-archive').value);try{const chats=await api(`/api/accounts/${enc(account)}/chats?${p}`);if(account!==state.account||request!==chatRequest)return;state.chats=chats||[];const list=$('#chat-list');list.replaceChildren();if(!chats.length)list.append(node('div','没有本地会话，请登录后执行同步。','empty'));for(const c of chats){const row=node('div','',`chat-item${state.chat===c.id?' active':''}`);row.append(node('div',(c.title||'?').trim().slice(0,2),'avatar'));const body=node('div','','body');const top=node('div','','top');top.append(node('span',c.title,'nm'));const pv=[KIND_LABEL[c.kind]||'会话',c.username?'@'+c.username:'',c.archived?'已归档':''].filter(Boolean).join(' · ');body.append(top,node('div',pv,'pv'));const foot=node('div','','foot');foot.append(node('span',KIND_LABEL[c.kind]||'会话',`kind ${['channel','group','user','topic'].includes(c.kind)?c.kind:'user'}`));body.append(foot);row.append(body);row.onclick=()=>selectChat(c);list.append(row)}updateNavCounts()}catch(e){if(account===state.account&&request===chatRequest)notice(e.message,true)}}
function isMultiChatMedia(){return state.view==='media'&&(state.mediaChats==='all'||(Array.isArray(state.mediaChats)&&state.mediaChats.length>0))}
function activeMediaChatIDs(){if(state.mediaChats==='all')return [];if(Array.isArray(state.mediaChats)&&state.mediaChats.length>0)return state.mediaChats;return state.chat!==null?[state.chat]:[]}
function mediaScopeKey(){return isMultiChatMedia()?JSON.stringify([state.account,'multi',state.mediaChats]):JSON.stringify([state.account,state.chat])}
function syncMediaChatPickerLabel(){
  const btn=$('#media-chat-picker-btn');if(!btn)return;
  if(state.mediaChats==='all'){btn.textContent=`💬 对话：全部对话 (${(state.chats||[]).length}) ▾`;if($('#media-chat-title'))$('#media-chat-title').textContent='全部对话'}
  else if(Array.isArray(state.mediaChats)&&state.mediaChats.length>0){
    if(state.mediaChats.length===1){const found=(state.chats||[]).find(c=>c.id===state.mediaChats[0]);const t=found?found.title:`会话 #${state.mediaChats[0]}`;btn.textContent=`💬 对话：${t} ▾`;if($('#media-chat-title'))$('#media-chat-title').textContent=t}
    else{btn.textContent=`💬 对话：已勾选 ${state.mediaChats.length} 个 ▾`;if($('#media-chat-title'))$('#media-chat-title').textContent=`已选 ${state.mediaChats.length} 个对话`}
  }else{
    btn.textContent=state.chat!==null?`💬 对话：${state.chatTitle||'当前会话'} ▾`:'💬 勾选要检索的对话 ▾';
    if($('#media-chat-title')&&state.chat!==null)$('#media-chat-title').textContent=state.chatTitle||'当前会话';
  }
}
function selectChat(chat){clearTimeout(conversationTimer);state.selection++;state.connectionRetry=0;state.conversationSyncSignature=null;const selection=state.selection;state.chat=chat.id;state.chatTitle=chat.title;state.mediaChats=null;state.topic=0;state.offset=0;state.media=[];state.messageOffset=0;$('#selected-chat').textContent=chat.title;if($('#media-chat-title'))$('#media-chat-title').textContent=chat.title||'当前会话';syncMediaChatPickerLabel();$('.conv')?.classList?.add('mobile-chat-open');clearChatData();setConversationStatus('syncing');loadChats();loadVisibleConversation();connectConversation(chat,selection);state.selectionSummary=null;renderSelectionBar();scheduleSelectionSummary(600)}
function clearChatData(){state.media=[];state.messages=[];state.total=0;state.messageTotal=0;renderConversation();renderMedia();$('#topic-filter').replaceChildren(new Option('全部话题',''));$('#topic-filter').disabled=true}
let conversationTimer;
function conversationVisible(){return !document.hidden&&['conversation','media'].includes(state.view)}
function loadVisibleConversation(){if(!conversationVisible())return Promise.resolve();return state.view==='media'?Promise.all([loadTopics(),loadMedia()]):loadConversation()}
function resumeConversation(){if(!conversationVisible()||!state.account||state.chat===null)return;loadVisibleConversation();refreshConversation(state.account,state.chat,state.selection,false)}
document.addEventListener('visibilitychange',()=>{clearTimeout(conversationTimer);if(!document.hidden){resumeConversation();scheduleFastDownloadPoll()}});
function setConversationStatus(status,indexed=0){state.connectionStatus=status;const el=$('#conversation-status');const labels={idle:'尚未同步',syncing:'正在同步对话',connected:indexed?`对话已同步 · 新增 ${indexed} 个媒体`:'对话已同步',failed:'对话同步失败 · 自动重试'};el.textContent=labels[status]||status;el.className=`pill ${status==='connected'?'':'muted'}`}
function scheduleConversation(account,chatID,selection,delay,start=false){clearTimeout(conversationTimer);if(!conversationVisible())return;conversationTimer=setTimeout(()=>{if(!conversationVisible()||selection!==state.selection||state.account!==account||state.chat!==chatID)return;if(start)connectConversation({id:chatID},selection);else refreshConversation(account,chatID,selection)},delay)}
function retryConversation(account,chatID,selection){state.connectionRetry=Math.min(state.connectionRetry+1,5);const delay=Math.min(60000,5000*2**(state.connectionRetry-1));scheduleConversation(account,chatID,selection,delay,true)}
async function connectConversation(chat,selection=state.selection){const account=state.account,chatID=chat.id;if(!conversationVisible()||selection!==state.selection||!account||state.chat!==chatID)return;if(state.connectionStatus!=='connected')setConversationStatus('syncing');const order=new URLSearchParams({client_id:conversationClient,selection:String(selection)});try{await api(`/api/accounts/${enc(account)}/chats/${chatID}/media/sync?${order}`,{method:'POST'});if(!conversationVisible()||selection!==state.selection)return;await refreshConversation(account,chatID,selection,false)}catch(e){if(!conversationVisible()||selection!==state.selection||state.account!==account||state.chat!==chatID)return;setConversationStatus('failed');notice('对话同步失败，正在自动重试',true);retryConversation(account,chatID,selection)}}
async function refreshConversation(account,chatID,selection=state.selection,refreshData=true){if(!conversationVisible()||selection!==state.selection||state.account!==account||state.chat!==chatID)return;try{const status=await readLocal(`/api/accounts/${enc(account)}/chats/${chatID}/media/sync`);if(!conversationVisible()||selection!==state.selection)return;if(status.status!=='syncing'||state.connectionStatus!=='connected')setConversationStatus(status.status,status.indexed||0);const signature=JSON.stringify(status);if(refreshData&&(status.status==='syncing'||(status.status==='connected'&&signature!==state.conversationSyncSignature)))await loadVisibleConversation();if(refreshData||status.status==='syncing')state.conversationSyncSignature=signature;if(!conversationVisible()||selection!==state.selection)return;if(status.status==='syncing')scheduleConversation(account,chatID,selection,1000);else if(status.status==='connected'){state.connectionRetry=0;scheduleConversation(account,chatID,selection,refreshData?15000:1000,refreshData)}else retryConversation(account,chatID,selection)}catch(e){if(!conversationVisible()||selection!==state.selection)return;setConversationStatus('failed');notice('对话同步失败，正在自动重试',true);retryConversation(account,chatID,selection)}}
async function loadTopics(){if(!state.account||state.chat===null)return;const request=++state.topicRequest,selection=state.selection,account=state.account,chat=state.chat;try{const topics=await readLocal(`/api/accounts/${enc(account)}/chats/${chat}/topics`);if(selection!==state.selection||request!==state.topicRequest||document.hidden||state.view!=='media')return;const select=$('#topic-filter');select.replaceChildren(new Option('全部话题',''));for(const topic of topics)select.append(new Option(`${topic.pinned?'📌 ':''}${topic.title}${topic.unread_count?' ('+topic.unread_count+')':''}`,String(topic.id)));select.disabled=!topics.length;select.value=state.topic?String(state.topic):''}catch(e){if(selection===state.selection&&request===state.topicRequest)notice(e.message,true)}}
function sizeFilterBytes(id){const raw=$('#'+id).value.trim();if(!raw)return '';const value=Number(raw),unit=Number($('#'+id+'-unit').value);if(!Number.isFinite(value)||value<0)throw new Error('大小筛选必须是非负数字');const bytes=Math.round(value*unit);if(!Number.isSafeInteger(bytes))throw new Error('大小筛选超出支持范围');return String(bytes)}
function mediaParams(offsetOverride=null,limitOverride=null){const p=new URLSearchParams({offset:String(offsetOverride??state.offset),limit:String(limitOverride??state.limit)});if(!isMultiChatMedia()&&state.topic)p.set('topic_id',String(state.topic));if(isMultiChatMedia()&&Array.isArray(state.mediaChats)&&state.mediaChats.length>0)p.set('chats',state.mediaChats.join(','));const query=$('#media-search').value.trim();if(query)p.set('q',query);for(const [id,key] of [['media-type','type'],['download-state','downloaded']])if($('#'+id).value)p.set(key,$('#'+id).value);const minSize=sizeFilterBytes('min-size'),maxSize=sizeFilterBytes('max-size');clearSizeFilterError();if(minSize&&maxSize&&Number(minSize)>Number(maxSize)){markSizeFilterError();throw new Error('最小大小不能大于最大大小');}if(minSize)p.set('min_size',minSize);if(maxSize)p.set('max_size',maxSize);const from=$('#date-from').value,to=$('#date-to').value;if(from)p.set('from',new Date(from+'T00:00:00Z').toISOString());if(to)p.set('to',new Date(to+'T23:59:59Z').toISOString());p.set('sort',state.sort||'date');p.set('dir',state.sortDir||'desc');return p}
async function loadMedia(force=false){const multi=isMultiChatMedia();if(!state.account||(!multi&&state.chat===null))return;const request=++state.mediaRequest,selection=state.selection,account=state.account,chat=state.chat,scope=mediaScopeKey();state.mediaAppending=false;const fetchLimit=state.media.length>state.limit?Math.min(state.media.length,500):state.limit;const url=multi?`/api/accounts/${enc(account)}/media?${mediaParams(state.offset,fetchLimit)}`:`/api/accounts/${enc(account)}/chats/${chat}/media?${mediaParams(state.offset,fetchLimit)}`;try{const data=await readLocal(url,force);if(selection!==state.selection||request!==state.mediaRequest||scope!==mediaScopeKey())return;state.media=data.items||[];state.total=data.total||0;if(!document.hidden&&state.view==='media')renderMedia()}catch(e){if(selection===state.selection&&request===state.mediaRequest)notice(e.message,true)}}
async function loadMoreMedia(){
  const multi=isMultiChatMedia();
  if(!state.account||(!multi&&state.chat===null)||state.mediaAppending)return;
  const nextOffset=state.offset+state.media.length;
  if(nextOffset>=state.total)return;
  state.mediaAppending=true;renderMediaPager();
  const request=++state.mediaRequest,selection=state.selection,account=state.account,chat=state.chat,scope=mediaScopeKey();
  const url=multi?`/api/accounts/${enc(account)}/media?${mediaParams(nextOffset,state.limit)}`:`/api/accounts/${enc(account)}/chats/${chat}/media?${mediaParams(nextOffset,state.limit)}`;
  try{
    const data=await api(url);
    if(selection!==state.selection||request!==state.mediaRequest||scope!==mediaScopeKey())return;
    const existing=new Set(state.media.map(m=>`${m.chat_id??chat}:${m.message_id}`));
    for(const item of (data.items||[])){const k=`${item.chat_id??chat}:${item.message_id}`;if(!existing.has(k)){existing.add(k);state.media.push(item)}}
    state.total=data.total||state.total;
    if(!document.hidden&&state.view==='media')renderMedia();
  }catch(e){if(selection===state.selection&&request===state.mediaRequest)notice('加载更多媒体失败：'+e.message,true)}
  finally{if(request===state.mediaRequest){state.mediaAppending=false;renderMediaPager()}}
}
async function loadConversation(force=false){if(!state.account||state.chat===null)return;const request=++state.messageRequest,selection=state.selection,account=state.account,chat=state.chat;try{const p=new URLSearchParams({offset:String(state.messageOffset),limit:String(state.messageLimit)});if(state.topic)p.set('topic_id',String(state.topic));if(state.convMediaOnly)p.set('media_only','true');if(state.convHideDownloaded)p.set('downloaded','false');if((state.convQuery||'').trim())p.set('q',state.convQuery.trim());const data=await readLocal(`/api/accounts/${enc(account)}/chats/${chat}/messages?${p}`,force);if(selection!==state.selection||request!==state.messageRequest)return;state.messages=data.items||[];state.messageTotal=data.total||0;if(!document.hidden&&state.view==='conversation')renderConversation()}catch(e){if(selection===state.selection&&request===state.messageRequest)notice(e.message,true)}}
let selectionBusy=false;
function setSelectionBusy(busy){selectionBusy=busy;for(const id of ['select-visible','select-matching','clear-matching'])$('#'+id).disabled=busy;for(const selector of ['#conversation-timeline','#media-body'])for(const cb of $(selector).querySelectorAll('input[type="checkbox"]'))cb.disabled=busy;if(!busy)syncMediaSelection()}
function invalidateSelectionReads(){state.mediaRequest++;state.messageRequest++;for(const [key,pending] of localReads)if(key.includes('/media?')||key.includes('/messages?'))pending.stale=true}
async function changeMediaSelection(media,cb){if(selectionBusy)return;const previous=!cb.checked;setSelectionBusy(true);try{await selectMedia(media,cb.checked);syncMediaSelection()}catch(e){cb.checked=previous;notice(e.message,true)}finally{setSelectionBusy(false);syncMediaSelection();scheduleSelectionSummary()}}
async function selectMedia(media,selected){const account=media.account_id||state.account,chat=media.chat_id??state.chat,selection=state.selection;if(account!==state.account||(!isMultiChatMedia()&&chat!==state.chat))throw new Error('会话已切换，请重新选择媒体');await api(`/api/accounts/${enc(account)}/chats/${chat}/media/${media.message_id}/selection`,{method:'PUT',body:JSON.stringify({selected})});if(selection!==state.selection)return;invalidateSelectionReads();media.selected=selected;const listed=state.media.find(m=>(m.chat_id??state.chat)===chat&&m.message_id===media.message_id);if(listed)listed.selected=selected;if(chat===state.chat){const message=state.messages.find(m=>m.id===media.message_id);if(message?.media)message.media.selected=selected}}
// Reuse unchanged controls and thumbnails; reconcile only changed IDs/order.
function reconcileRows(list,items,key,signature,create,emptyText,emptyCreate){
  const previous=list.rowCache||new Map(),next=new Map();let changed=false;
  const entries=items.length?items:[null];
  for(const [index,item] of entries.entries()){
    const id=item===null?'empty':key(item),stamp=item===null?emptyText:signature(item);let entry=previous.get(id);
    if(!entry||entry.signature!==stamp){entry={signature:stamp,node:item===null?(emptyCreate?emptyCreate():node('div',emptyText,'empty')):create(item)};changed=true}
    next.set(id,entry);const at=list.children[index];if(at!==entry.node){list.insertBefore(entry.node,at||null);changed=true}
  }
  const kept=new Set([...next.values()].map(entry=>entry.node));for(const row of [...list.children])if(!kept.has(row)){row.remove();changed=true}
  list.rowCache=next;return changed;
}
function mediaRowKey(m){return JSON.stringify([m.account_id||state.account,m.chat_id??state.chat,m.message_id])}
function mediaRowSignature(item){return JSON.stringify(item,(key,value)=>key==='selected'?undefined:value)}
function syncMediaSelection(){
  for(const [selector,items] of [['#conversation-timeline',state.messages.filter(m=>m.media).map(m=>m.media)],['#media-body',state.media]]){
    const selected=new Map(items.map(m=>[mediaRowKey(m),!!m.selected]));
    for(const row of $(selector).children){if(!selected.has(row.dataset.mediaKey))continue;const checked=selected.get(row.dataset.mediaKey),cb=row.querySelector('input[type="checkbox"]');if(cb&&!cb.disabled)cb.checked=checked;const box=row.querySelector('.message-media');if(box)box.classList.toggle('selected',checked)}
  }
  renderMediaSummary();
}
function renderConversation(){
  const timeline=$('#conversation-timeline'),scope=JSON.stringify([state.account,state.chat,state.topic,state.messageOffset]),top=timeline.scrollTop;
  const follow=state.messageOffset===0&&(timeline.messageScope!==scope||state.scrollToLatest||timeline.scrollHeight-top-timeline.clientHeight<=64);
  const changed=reconcileRows(timeline,state.messages,m=>JSON.stringify([state.account,state.chat,m.id]),mediaRowSignature,createMessageRow,state.connectionStatus==='failed'?'对话同步失败，正在自动重试。':'正在加载对话…');
  timeline.messageScope=scope;
  $('#conversation-summary').textContent=`${state.messageTotal} 条消息 · 当前 ${state.messages.length} 条`;$('#older-messages').disabled=state.messageOffset+state.messageLimit>=state.messageTotal;$('#latest-messages').disabled=state.messageOffset===0;renderMediaSummary();syncMediaSelection();if(follow&&(changed||state.scrollToLatest))timeline.scrollTop=timeline.scrollHeight;else if(changed)timeline.scrollTop=top;state.scrollToLatest=false;
}
function createMessageRow(message){const bubble=node('article','',`message-bubble${message.outgoing?' outgoing':''}`);const head=node('div','', 'message-head');head.append(node('strong',message.sender_name||`发送者 ${message.sender_id||''}`),node('time',new Date(message.date).toLocaleString()));bubble.append(head);if(message.text)bubble.append(node('p',message.text,'message-text'));if(message.media){const media=node('div','',`message-media ${message.media.selected?'selected':''}`);const visual=mediaThumbnail(message.media);if(visual)media.append(visual);const details=node('span');const titleEl=node('strong',message.media.file_name);if(message.media.downloaded)titleEl.append(node('span','✓ 已下载','media-done-pill'));details.append(titleEl,node('small',`${message.media.media_type} · ${fmtBytes(message.media.size)}`));const quickDl=node('button','⬇ 下载','media-quick-dl');quickDl.type='button';quickDl.title='打开下载配置窗口（单个下载）';quickDl.onclick=e=>{e.preventDefault();e.stopPropagation();openSingleDownloadDialog(message.media)};const selector=node('label','选择','media-selector');const cb=document.createElement('input');cb.type='checkbox';cb.checked=message.media.selected;cb.disabled=selectionBusy;cb.onchange=()=>changeMediaSelection(message.media,cb);selector.prepend(cb);media.append(details,quickDl,selector);bubble.append(media)}if(message.media)bubble.dataset.mediaKey=mediaRowKey(message.media);return bubble}
function visibleSelectedMedia(){const pool=state.view==='media'?state.media:state.messages.filter(m=>m.media).map(m=>m.media);const seen=new Set(),out=[];for(const m of pool){if(!m||!m.selected)continue;const k=`${m.chat_id??state.chat}:${m.message_id}`;if(seen.has(k))continue;seen.add(k);out.push(m)}return out}
function renderMediaSummary(){const pageCount=visibleSelectedMedia().length;const key=mediaScopeKey();const chatTotal=(state.selectionSummary&&state.selectionSummary.key===key)?(state.selectionSummary.count||0):0;const extra=Math.max(0,chatTotal-pageCount);const scopeName=isMultiChatMedia()?'所选对话':'本会话';$('#media-summary').textContent=extra>0?`当前页已选 ${pageCount} 个 · ${scopeName}共 ${chatTotal} 个`:`当前页已选 ${pageCount} 个媒体`;const clearAllBtn=$('#clear-all-selection');if(clearAllBtn){clearAllBtn.hidden=extra<=0;if(extra>0)clearAllBtn.textContent=`清空${scopeName}全部已选 (${chatTotal})`}renderSelectionBar()}
// Sidebar identity follows the logged-in Telegram account, never a fixed name.
function renderNavUser(s){const name=s&&s.status==='authorized'?(s.display_name||s.username||s.account_id||''):'';$('#nav-user-name').textContent=name||'未登录';$('#nav-avatar').textContent=(name||'TG').trim().slice(0,name?1:2).toUpperCase();$('#nav-user-sub').textContent=name?(s.username?'@'+s.username:`账号 ${s.account_id||state.account||''}`):'自托管媒体下载工作站'}
// Chat-wide selection (all pages and filters) reported by the server.
let selectionSummaryTimer=0;
function renderSelectionBar(){const summary=state.selectionSummary;const key=mediaScopeKey();const chatCount=summary&&summary.key===key?summary.count:0;const chatBytes=summary&&summary.key===key?summary.bytes:0;const pageItems=visibleSelectedMedia();const pageCount=pageItems.length,pageBytes=pageItems.reduce((s,m)=>s+(m.size||0),0);const hasScope=state.chat!==null||isMultiChatMedia();const bar=$('#selection-bar');if(bar){bar.hidden=!chatCount||state.chat===null;if(chatCount)$('#selection-bar-text').textContent=`已选 ${chatCount} 个媒体 · 约 ${fmtBytes(chatBytes)}`}const mbar=$('#media-selection-bar');if(mbar){const activeCount=pageCount||chatCount,activeBytes=pageCount?pageBytes:chatBytes;mbar.hidden=!activeCount||!hasScope;if(activeCount&&$('#media-selection-bar-text')){$('#media-selection-bar-text').textContent=pageCount&&chatCount>pageCount?`当前页已选 ${pageCount} 个（${fmtBytes(pageBytes)}）· 共 ${chatCount} 个`:`已选 ${activeCount} 个媒体 · 约 ${fmtBytes(activeBytes)}`}}}
function scheduleSelectionSummary(delay=400){clearTimeout(selectionSummaryTimer);if(!state.account||(state.chat===null&&!isMultiChatMedia()))return;selectionSummaryTimer=setTimeout(loadSelectionSummary,delay)}
async function loadSelectionSummary(){const account=state.account,multi=isMultiChatMedia(),chat=state.chat,key=mediaScopeKey();if(!account||(!multi&&chat===null))return;try{const qs=multi&&Array.isArray(state.mediaChats)&&state.mediaChats.length?`?chats=${state.mediaChats.join(',')}`:'';const url=multi?`/api/accounts/${enc(account)}/media/selection/summary${qs}`:`/api/accounts/${enc(account)}/chats/${chat}/selection/summary`;const s=await api(url);if(key!==mediaScopeKey())return;state.selectionSummary={key,count:s.count||0,bytes:s.bytes||0};renderMediaSummary()}catch(e){}}
async function clearChatSelection(){const multi=isMultiChatMedia();if((!multi&&state.chat===null)||selectionBusy)return;const selection=state.selection;setSelectionBusy(true);try{const r=multi?await api(`/api/accounts/${enc(state.account)}/media/selection`,{method:'POST',body:JSON.stringify({selected:false,chats:activeMediaChatIDs(),q:'',types:[],topic_id:0,min_size:0,max_size:0})}):await api(`/api/accounts/${enc(state.account)}/chats/${state.chat}/selection`,{method:'POST',body:JSON.stringify({selected:false,q:'',types:[],topic_id:0,min_size:0,max_size:0})});if(selection!==state.selection)return;invalidateSelectionReads();notice(`已清空 ${r.updated} 项选择`);state.selectionSummary=null;renderSelectionBar();await loadVisibleConversation()}catch(e){notice(e.message,true)}finally{setSelectionBusy(false);scheduleSelectionSummary(0)}}
function renderMediaPager(){
  const total=state.total||0,limit=Math.max(1,state.limit||50);
  const loadedEnd=state.offset+state.media.length;
  const page=Math.floor(state.offset/limit)+1,totalPages=Math.max(1,Math.ceil(total/limit));
  const hasMore=loadedEnd<total;
  const label=$('#page-label');
  if(label){
    if(!total)label.textContent='第 1 / 1 页 · 共 0 项';
    else if(state.offset===0&&!hasMore)label.textContent=totalPages===1?`已显示全部 ${total} 项（仅 1 页）`:`已加载全部 ${total} 项`;
    else label.textContent=`已加载 ${state.offset+1}–${loadedEnd} / 共 ${total} 项 · 第 ${page} / ${totalPages} 页`;
  }
  $('#prev-page').disabled=state.offset===0;
  $('#next-page').disabled=!hasMore;
  const lazyBar=$('#media-lazy-bar'),lazyStatus=$('#media-lazy-status'),loadMoreBtn=$('#media-load-more');
  if(lazyBar&&lazyStatus){
    if(!total){lazyBar.hidden=true}
    else if(state.mediaAppending){lazyBar.hidden=false;lazyStatus.textContent='正在懒加载下一批媒体…';if(loadMoreBtn)loadMoreBtn.hidden=true}
    else if(hasMore){lazyBar.hidden=false;lazyStatus.textContent=`已加载 ${loadedEnd} / ${total} 项 · 向下滚动自动加载更多`;if(loadMoreBtn)loadMoreBtn.hidden=false}
    else{lazyBar.hidden=false;lazyStatus.textContent=`已加载全部 ${total} 项`;if(loadMoreBtn)loadMoreBtn.hidden=true}
  }
}
function renderMedia(){const body=$('#media-body');reconcileRows(body,state.media,mediaRowKey,mediaRowSignature,createMediaRow,'当前筛选没有媒体',()=>{const tr=node('tr'),td=node('td','当前筛选没有媒体','empty');td.colSpan=8;tr.append(td);return tr});syncMediaSelection();renderMediaPager()}
function createMediaRow(m){const tr=node('tr');const cb=document.createElement('input');cb.type='checkbox';cb.checked=m.selected;cb.disabled=selectionBusy;cb.onchange=()=>changeMediaSelection(m,cb);const c0=node('td');c0.append(cb);const name=node('td','', 'filename');const titleEl=node('strong',m.file_name);if(m.downloaded)titleEl.append(node('span','✓ 已下载','media-done-pill'));const metaEl=node('div','','meta');if(isMultiChatMedia()&&m.chat_title)metaEl.append(node('span',`💬 ${m.chat_title}`,'media-chat-tag'));metaEl.append(document.createTextNode(m.mime_type||''));name.append(titleEl,metaEl);const preview=node('td','—','thumbnail-cell'),thumbnail=mediaThumbnail(m);if(thumbnail)preview.replaceChildren(thumbnail);const dlCell=node('td');const dlBtn=node('button','⬇ 下载','media-quick-dl');dlBtn.type='button';dlBtn.title='打开下载配置窗口（单个下载）';dlBtn.onclick=()=>openSingleDownloadDialog(m);dlCell.append(dlBtn);tr.append(c0,name,node('td',m.media_type),preview,node('td',fmtBytes(m.size)),node('td',new Date(m.date).toLocaleString()),node('td',m.caption||`消息 #${m.message_id}`,'caption'),dlCell);tr.dataset.mediaKey=mediaRowKey(m);return tr}
async function setVisible(selected){const items=state.view==='conversation'?state.messages.filter(m=>m.media).map(m=>m.media):state.media;if(!items.length||selectionBusy)return;setSelectionBusy(true);const account=state.account,multi=isMultiChatMedia(),chat=state.chat,selection=state.selection;try{const r=multi?await api(`/api/accounts/${enc(account)}/media/selection`,{method:'POST',body:JSON.stringify({selected,items:items.map(m=>({chat_id:m.chat_id,message_id:m.message_id}))})}):await api(`/api/accounts/${enc(account)}/chats/${chat}/selection`,{method:'POST',body:JSON.stringify({selected,message_ids:items.map(m=>m.message_id)})});if(selection!==state.selection)return;invalidateSelectionReads();notice(`已更新当前页 ${r.updated} 项选择`);const keys=new Set(items.map(m=>`${m.chat_id??chat}:${m.message_id}`));if(r.updated!==keys.size){await loadVisibleConversation();return}for(const m of [...state.media,...state.messages.filter(m=>m.media).map(m=>m.media)])if(keys.has(`${m.chat_id??chat}:${m.message_id}`))m.selected=selected;syncMediaSelection()}catch(e){notice(e.message,true)}finally{setSelectionBusy(false);scheduleSelectionSummary()}}
async function setMatching(selected){const multi=isMultiChatMedia();if((!multi&&state.chat===null)||selectionBusy)return;const selection=state.selection;setSelectionBusy(true);try{const params=mediaParams(),downloaded=params.has('downloaded')?params.get('downloaded')==='true':undefined;const body={selected,q:params.get('q')||'',types:params.has('type')?[params.get('type')]:[],topic_id:multi?0:state.topic,downloaded,min_size:Number(params.get('min_size'))||0,max_size:Number(params.get('max_size'))||0,date_from:params.get('from')||undefined,date_to:params.get('to')||undefined};if(multi)body.chats=activeMediaChatIDs();const r=multi?await api(`/api/accounts/${enc(state.account)}/media/selection`,{method:'POST',body:JSON.stringify(body)}):await api(`/api/accounts/${enc(state.account)}/chats/${state.chat}/selection`,{method:'POST',body:JSON.stringify(body)});if(selection!==state.selection)return;invalidateSelectionReads();notice(`已更新 ${r.updated} 项选择`);await loadVisibleConversation()}catch(e){notice(e.message,true)}finally{setSelectionBusy(false);scheduleSelectionSummary()}}
let queueBusy=false;
async function queueSelected(){
  if(queueBusy)return;if(state.chat===null)return notice('请先选择会话',true);
  queueBusy=true;$('#queue-selected').disabled=true;$('#selection-bar-queue').disabled=true;$('#queue-result').textContent='正在添加任务…';
  try{const r=await api(`/api/accounts/${enc(state.account)}/chats/${state.chat}/downloads`,{method:'POST'});
    const text=r.selected===0?'没有选中媒体，请先勾选':`添加完成：新增 ${r.created} 个，已存在 ${r.existing} 个`;
    $('#queue-result').textContent=text;notice(text);await loadDownloads(true);if(typeof scheduleSelectionSummary==='function')scheduleSelectionSummary(0);
  }catch(e){const text=`添加结果未确认，请先刷新下载队列再重试：${e.message}`;$('#queue-result').textContent=text;notice(text,true)}
  finally{queueBusy=false;$('#queue-selected').disabled=false;$('#selection-bar-queue').disabled=false}
}
let downloadsLoading=null,downloadsAgain=false,downloadRequest=0;
async function loadDownloads(force=false){
  if(downloadsLoading){if(force){downloadRequest++;downloadsAgain=true}return downloadsLoading}
  const request=++downloadRequest,root=state.dirs.root;
  downloadsLoading=(async()=>{try{const downloads=await api('/api/downloads');if(request!==downloadRequest||root!==state.dirs.root)return;const signature=JSON.stringify(downloads.map(task=>[task.id,task.status,task.file_name,task.expected_size,task.last_error||'',task.target_path]));state.downloads=downloads;const visible=new Set(visibleDownloads().map(task=>task.id));state.selectedDownloads=new Set([...state.selectedDownloads].filter(id=>visible.has(id)));if(!force&&signature===state.downloadSignature){updateDownloadProgress();renderDownloadSelectionSummary();return}state.downloadSignature=signature;renderDownloads()}catch(e){if(request===downloadRequest&&root===state.dirs.root)notice(e.message,true)}finally{downloadsLoading=null;scheduleFastDownloadPoll();if(downloadsAgain){downloadsAgain=false;await loadDownloads(true)}}})();
  return downloadsLoading;
}
function authorizedRoots(){const roots=Array.isArray(state.dirs.roots)&&state.dirs.roots.length?state.dirs.roots:(state.dirs.root?[state.dirs.root]:[]);return [...roots].sort((a,b)=>b.length-a.length)}
function taskRootOf(task){const target=task.target_path||'';for(const r of authorizedRoots()){if(target===r||target.startsWith(r+'/'))return r}return ''}
function taskSaveLabel(task){const owner=taskRootOf(task),target=task.target_path||'';if(!owner)return '';const rest=target.slice(owner.length).replace(/^\/+/,'');const slash=rest.lastIndexOf('/');const dir=slash>0?rest.slice(0,slash):'';return dir?`${rootShort(owner)} / ${dir}`:rootShort(owner)}
function taskInActiveRoot(task){if(!state.dirs.root||state.dirs.error)return false;const owner=taskRootOf(task);if(!owner)return false;const filter=state.downloadRootFilter||'all';return filter==='all'?true:owner===filter}
function visibleDownloads(){const inRoot=state.downloads.filter(task=>taskInActiveRoot(task));const outside=state.downloads.length-inRoot.length;state.outsideRootCount=outside;const scoped=state.downloadView==='completed'?inRoot.filter(task=>task.status==='completed'):inRoot.filter(task=>task.status!=='completed');const filtered=state.downloadView==='completed'?scoped.filter(downloadQueryMatch):scoped.filter(task=>downloadFilterMatch(task)&&downloadQueryMatch(task));const sortBy=state.downloadSort||'default';if(sortBy==='speed')return [...filtered].sort((a,b)=>(b.speed_bps||0)-(a.speed_bps||0));if(sortBy==='size')return [...filtered].sort((a,b)=>(b.expected_size||0)-(a.expected_size||0));if(sortBy==='name')return [...filtered].sort((a,b)=>String(a.file_name||'').localeCompare(String(b.file_name||''),'zh-CN'));if(sortBy==='newest')return [...filtered].sort((a,b)=>String(b.created_at||'').localeCompare(String(a.created_at||'')));return filtered}
const DOWNLOAD_FILTERS={all:null,active:['running','queued','retry_wait','network_wait'],paused:['paused'],failed:['failed','canceled','blocked_source_changed']};
function downloadFilterMatch(task){const statuses=DOWNLOAD_FILTERS[state.downloadFilter||'all'];return !statuses||statuses.includes(task.status)}
function downloadQueryMatch(task){const q=(state.downloadQuery||'').trim().toLowerCase();return !q||String(task.file_name||'').toLowerCase().includes(q)||taskSaveLabel(task).toLowerCase().includes(q)}
function setDownloadFilter(filter){if(!(filter in DOWNLOAD_FILTERS))return;state.downloadFilter=filter;document.querySelectorAll('#dl-filter [data-dl-filter]').forEach(c=>c.setAttribute('aria-pressed',String(c.dataset.dlFilter===filter)));const visible=new Set(visibleDownloads().map(task=>task.id));state.selectedDownloads=new Set([...state.selectedDownloads].filter(id=>visible.has(id)));renderDownloads()}
function renderDownloadSelectionSummary(){const tasks=visibleDownloads();const outside=state.outsideRootCount||0;const summaryEl=$('#download-task-summary');if(state.dirs.error)summaryEl.textContent='下载目录读取失败（正在自动重试，或点击刷新）';else if(!state.dirs.root)summaryEl.textContent='正在读取下载目录…';else summaryEl.textContent=`${tasks.length} 个任务 · 已选 ${state.selectedDownloads.size} 个${outside?` · 其他根目录 ${outside} 个（切回可查看/删除）`:''}`;$('#view-downloads')?.classList?.toggle('has-dl-sel',state.selectedDownloads.size>0);$('#delete-selected-downloads').disabled=!state.selectedDownloads.size||downloadBatchBusy;for(const id of ['pause-selected-downloads','start-selected-downloads','prioritize-selected-downloads']){const b=$('#'+id);b.hidden=!state.selectedDownloads.size||state.downloadView==='completed';b.disabled=downloadBatchBusy}const retry=$('#retry-failed-downloads');if(retry){const failed=failedDownloadIDs().length;retry.hidden=!failed||state.downloadView==='completed';retry.disabled=downloadBatchBusy;retry.textContent=`↻ 重试失败（${failed}）`}const startAll=$('#xl-start-all'),pauseAll=$('#xl-pause-all');if(startAll){const canStart=tasks.some(t=>['paused','failed','canceled'].includes(t.status));startAll.hidden=state.downloadView==='completed';startAll.disabled=downloadBatchBusy||!canStart}if(pauseAll){const canPause=tasks.some(t=>['running','queued','retry_wait','network_wait'].includes(t.status));pauseAll.hidden=state.downloadView==='completed';pauseAll.disabled=downloadBatchBusy||!canPause}syncDownloadTabLabels()}
function syncDownloadTabLabels(){const inAuth=state.downloads.filter(t=>state.dirs.root&&!state.dirs.error&&!!taskRootOf(t));const activeN=inAuth.filter(t=>t.status!=='completed').length,doneN=inAuth.filter(t=>t.status==='completed').length;const qt=$('#download-queue-tab'),ct=$('#download-completed-tab');if(qt&&state.downloads.length)qt.textContent=`下载队列 (${activeN})`;else if(qt)qt.textContent='下载队列';if(ct&&state.downloads.length)ct.textContent=`完成队列 (${doneN})`;else if(ct)ct.textContent='完成队列'}
function failedDownloadIDs(){return state.downloads.filter(task=>taskInActiveRoot(task)&&['failed','canceled'].includes(task.status)).map(task=>task.id)}
function dlExt(name){const m=/\.([A-Za-z0-9]+)$/.exec(name||'');return m?m[1].toUpperCase():'FILE'}
function dlKind(name){const e=dlExt(name).toLowerCase();if(['mp4','mkv','avi','mov','wmv','flv','ts','webm','m4v','rmvb','mpg','mpeg'].includes(e))return'video';if(['mp3','flac','aac','ogg','wav','m4a','ape','wma'].includes(e))return'audio';if(['jpg','jpeg','png','gif','webp','bmp','heic','svg'].includes(e))return'image';if(['zip','rar','7z','tar','gz','bz2','xz','iso'].includes(e))return'archive';if(['pdf','doc','docx','xls','xlsx','ppt','pptx','txt','epub','mobi'].includes(e))return'doc';return'other'}
function downloadErrorText(error,blocked=false){
  const raw=String(error||'');
  const labels={
    'existing target size differs from expected source':'目标文件大小与预期源不一致',
    'existing target is not owned by a fully downloaded task':'目标文件归属无法确认（当前任务未完整下载）',
    'part file is larger than expected source':'临时文件大小超过预期源',
    source_unavailable:'恢复探测失败（历史原因未保留）',
    source_probe_failed:'源校验失败',source_probe_storage_failed:'源校验遇到存储错误',
    source_probe_catalog_missing:'源索引记录缺失',source_probe_read_failed:'源读取校验失败'
  };
  const key=Object.keys(labels).find(code=>raw===code||raw.startsWith(code+':')||raw.startsWith(code+' '));
  let text=key?labels[key]:raw||'历史原因未保留';
  if(raw.startsWith('source_probe_')){
    const match=/^(source_probe_(?:failed|storage_failed|catalog_missing|read_failed))(?::(resolve|bind|stat|read))?$/.exec(raw);
    if(!match||(match[1]==='source_probe_read_failed'&&match[2]&&match[2]!=='read'))text='源校验失败（诊断代码未识别，请检查）';
    else{
      text=labels[match[1]];
      const stage={resolve:'解析来源',bind:'绑定源信息',stat:'检查本地文件',read:'读取源数据'}[match[2]];
      if(stage)text+=`（${stage}）`;
    }
  }
  if(blocked)text+='；需检查源信息、同路径任务及文件归属，不自动重试或改动文件';
  return text;
}
function dlStatusLabel(s){return {running:'正在下载',queued:'排队等待',paused:'已暂停',completed:'已完成',failed:'下载失败',canceled:'已取消',blocked_source_changed:'校验冲突 · 需检查',retry_wait:'等待重试',network_wait:'等待网络恢复'}[s]||s}
function dlStatusText(task){return dlStatusLabel(task.status)+` · `+(task.status==='completed'?fmtBytes(task.expected_size):`${fmtBytes(task.downloaded_bytes)} / ${fmtBytes(task.expected_size)}`)}
function updateDownloadProgress(){const now=performance.now();state.dlSeen=state.dlSeen||{};const tasks=new Map(visibleDownloads().map(task=>[task.id,task]));for(const row of $('#download-list').children){const task=tasks.get(row.dataset.taskId);if(!task)continue;const label=row.querySelector('.download-progress-label'),fill=row.querySelector('.download-progress-fill'),pctEl=row.querySelector('.dl-pct'),speedEl=row.querySelector('.dl-speed');const pct=task.expected_size?Math.min(100,task.downloaded_bytes/task.expected_size*100):0;if(pctEl)pctEl.textContent=pct.toFixed(1)+'%';if(label)label.textContent=dlStatusText(task);if(fill){fill.style.width=pct+'%';fill.parentElement.classList.toggle('done',task.status==='completed')}if(speedEl){if(task.status==='running'){const prev=state.dlSeen[task.id];if(typeof task.speed_bps==='number'&&task.speed_bps>0){const eta=fmtEta(task.eta_seconds);speedEl.textContent=fmtSpeed(task.speed_bps)+(eta?` · 剩余 ${eta}`:'')}else if(prev&&now>prev.ts){const bps=Math.max(0,(task.downloaded_bytes-prev.bytes)/((now-prev.ts)/1000));speedEl.textContent=bps>=1?fmtBytes(bps)+'/s':(bps>0?'<1 KB/s':'连接中…')}else{speedEl.textContent='测速中…'}state.dlSeen[task.id]={bytes:task.downloaded_bytes,ts:now}}else{delete state.dlSeen[task.id];speedEl.textContent=task.status==='queued'?'等待中':''}}}}
function syncDownloadSelection(){for(const row of $('#download-list').children){const selected=state.selectedDownloads.has(row.dataset.taskId);row.classList.toggle('selected',selected);const cb=row.querySelector('input[type="checkbox"]');if(cb)cb.checked=selected}renderDownloadSelectionSummary()}
function renderDownloads(){const list=$('#download-list'),tasks=visibleDownloads();let empty='';if(state.dirs.error){empty='下载目录读取失败，暂无法按目录筛选任务（正在自动重试，也可点击右上角「刷新」）。'}else if(!state.dirs.root){empty='正在读取下载目录…'}else if(state.downloadView==='completed'){empty=state.outsideRootCount?`当前根目录没有已完成任务；另有 ${state.outsideRootCount} 个任务在其他根目录（切换回该根目录可查看/删除）`:'完成队列为空'}else{const completedInRoot=state.downloads.filter(task=>taskInActiveRoot(task)&&task.status==='completed').length;const extraRoot=state.outsideRootCount?`；另有 ${state.outsideRootCount} 个任务在其他根目录（切换回该根目录可查看/删除）`:'';empty=completedInRoot&&!((state.downloadQuery||'').trim())&&(state.downloadFilter||'all')==='all'?`当前没有进行中的下载任务；本根目录已有 ${completedInRoot} 个已完成任务，请切换到「完成队列」查看${extraRoot}`:(state.outsideRootCount?`当前根目录没有下载任务${extraRoot}`:'下载队列为空')}const limit=Math.max(60,state.downloadRenderLimit||60);const shown=tasks.length>limit?tasks.slice(0,limit):tasks;reconcileRows(list,shown,t=>t.id,t=>JSON.stringify([t.status,t.file_name,t.expected_size,t.last_error||'',t.target_path]),createDownloadRow,empty);const dlLazy=$('#download-lazy-bar'),dlStatus=$('#download-lazy-status');if(dlLazy&&dlStatus){const more=tasks.length-shown.length;dlLazy.hidden=more<=0;if(more>0)dlStatus.textContent=`已渲染 ${shown.length} / ${tasks.length} 个任务（剩余 ${more} 个滚动到底自动加载）`}syncDownloadSelection();updateDownloadProgress();if(typeof updateNavCounts==='function')updateNavCounts()}
function loadMoreDownloads(all=false){const total=visibleDownloads().length;state.downloadRenderLimit=all?Math.max(total,60):Math.min(total,(state.downloadRenderLimit||60)+60);renderDownloads()}
function createDownloadRow(t){const row=node('div','',`download-item${state.selectedDownloads.has(t.id)?' selected':''}${t.status==='completed'?' done':''}${t.status==='running'?' running':''}`);row.dataset.taskId=t.id;row.oncontextmenu=e=>{e.preventDefault();openTaskContextMenu(t,e)};const cb=document.createElement('input');cb.type='checkbox';cb.checked=state.selectedDownloads.has(t.id);cb.onclick=e=>{cb.shiftRange=!!e?.shiftKey};cb.onchange=()=>{const range=cb.shiftRange&&state.lastDownloadToggle?downloadRange(state.lastDownloadToggle,t.id):[t.id];cb.shiftRange=false;for(const id of range)cb.checked?state.selectedDownloads.add(id):state.selectedDownloads.delete(id);state.lastDownloadToggle=t.id;if(range.length>1)syncDownloadSelection();else{row.classList.toggle('selected',cb.checked);renderDownloadSelectionSummary()}};row.append(cb);const ico=node('span',undefined,'dl-ico '+dlKind(t.file_name));const icoTxt=document.createElement('b');icoTxt.textContent=dlExt(t.file_name);ico.append(icoTxt);ico.title=dlKind(t.file_name);row.append(ico);const main=node('div','','dl-main');const title=node('div','','dl-title');const nameEl=node('strong',t.file_name);if(t.status==='completed'){nameEl.title='点击预览/打开，右键查看更多管理选项';nameEl.onclick=()=>previewCompletedTask(t)}title.append(nameEl);const savePath=taskSaveLabel(t);if(savePath){const tag=node('span',`📁 ${savePath}`,'dl-path-tag');tag.title=t.target_path||savePath;title.append(tag)}title.append(node('span',fmtBytes(t.expected_size),'dl-size'));main.append(title);const line=node('div','','dl-line');const bar=node('div','','progress');const fill=node('i',undefined,'download-progress-fill');fill.style.width=(t.expected_size?Math.min(100,t.downloaded_bytes/t.expected_size*100):0)+'%';if(t.status==='completed')bar.classList.add('done');bar.append(fill);const pct=node('span',undefined,'dl-pct');pct.textContent=(t.expected_size?Math.min(100,t.downloaded_bytes/t.expected_size*100):0).toFixed(1)+'%';const status=node('span',dlStatusText(t),'meta download-progress-label dl-status');const speed=node('span',t.status==='queued'?'等待中':'','dl-speed');line.append(bar,pct,status,speed);main.append(line);if(t.last_error||t.status==='blocked_source_changed'){const error=node('div',downloadErrorText(t.last_error,t.status==='blocked_source_changed'),'error-text');error.title=error.textContent;main.append(error)}row.append(main);const actions=node('div','', 'download-actions');const allowed=['running','network_wait'].includes(t.status)?['pause','cancel']:t.status==='queued'||t.status==='retry_wait'?['prioritize','pause']:t.status==='paused'?['resume','prioritize','cancel']:['failed','canceled'].includes(t.status)?['retry','delete']:t.status==='completed'?['preview','save','delete']:[];for(const action of allowed){if(action==='preview'){const kind=dlKind(t.file_name);if(!['video','image','audio'].includes(kind))continue;const b=node('button',kind==='image'?'👁 预览':'▶ 播放','secondary xl-act-play');b.type='button';b.onclick=()=>previewCompletedTask(t);actions.append(b);continue}if(action==='save'){const b=node('button','⬇ 另存','secondary');b.type='button';b.title='下载到本地设备';b.onclick=()=>downloadTaskToBrowser(t);actions.append(b);continue}if(action==='prioritize'){const b=node('button','⬆ 优先','secondary');b.type='button';b.title='插队到队列最前面';b.onclick=()=>prioritizeSingleTask(t.id);actions.append(b);continue}if(action==='delete'){const b=node('button','删除','secondary xl-act-del');b.type='button';b.onclick=()=>deleteDownloadsByIDs([t.id]);actions.append(b);continue}const label={pause:'暂停',resume:'继续',cancel:'取消',retry:'重试'}[action];const b=node('button',label,'secondary');b.type='button';b.onclick=()=>downloadAction(t.id,action);actions.append(b)}row.append(actions);const more=node('button','⋯','secondary xl-act-more');more.type='button';more.title='更多管理操作';more.setAttribute('aria-label','更多管理操作');more.onclick=e=>{e.stopPropagation();openTaskContextMenu(t,e)};row.append(more);return row}
function previewCompletedTask(task){const url=`/api/downloads/${enc(task.id)}/content`,kind=dlKind(task.file_name);previewDownloadedFile({name:task.file_name,url,mime_type:kind==='video'?'video/mp4':kind==='image'?'image/jpeg':kind==='audio'?'audio/mpeg':''})}
function downloadTaskToBrowser(task){const a=document.createElement('a');a.href=`/api/downloads/${enc(task.id)}/content?download=1`;a.download=task.file_name||'download';document.body.append?.(a);a.click?.();a.remove?.()}
async function copyText(text,label='内容'){const value=String(text||'');if(!value)return notice(`没有可复制的${label}`,true);try{if(navigator.clipboard?.writeText){await navigator.clipboard.writeText(value);return notice(`已复制${label}`)}throw new Error('no clipboard')}catch(e){try{const ta=document.createElement('textarea');ta.value=value;document.body.append?.(ta);ta.select?.();document.execCommand?.('copy');ta.remove?.();notice(`已复制${label}`)}catch(err){notice(`${label}：${value}`)}}}
function closeTaskContextMenu(){const menu=$('#xl-ctx-menu');if(menu){menu.classList.add('hidden');menu.replaceChildren()}const bg=$('#xl-ctx-backdrop');if(bg)bg.classList.add('hidden');for(const el of ($('#download-list')?.children||[]))el.classList?.remove('ctx-target')}
function openTaskContextMenu(task,event){
  const menu=$('#xl-ctx-menu');if(!menu)return;
  closeTaskContextMenu();
  const isMulti=state.selectedDownloads.has(task.id)&&state.selectedDownloads.size>1;
  if(!isMulti){state.selectedDownloads=new Set([task.id]);syncDownloadSelection()}
  for(const el of ($('#download-list')?.children||[]))if(el.dataset?.taskId===task.id)el.classList?.add('ctx-target');
  const ids=isMulti?[...state.selectedDownloads]:[task.id];
  const targets=state.downloads.filter(x=>ids.includes(x.id));
  const addHead=text=>menu.append(node('div',text,'xl-ctx-head'));
  const addSep=()=>menu.append(node('div',undefined,'xl-ctx-sep'));
  const addItem=(ico,label,fn,danger=false)=>{const b=node('button','',`xl-ctx-item${danger?' xl-ctx-danger':''}`);b.type='button';b.setAttribute('role','menuitem');b.append(node('span',ico,'ico'),node('span',label));b.onclick=e=>{e.stopPropagation();closeTaskContextMenu();fn()};menu.append(b)};
  if(isMulti){
    addHead(`已选 ${targets.length} 个任务`);
    if(targets.some(t=>['paused','failed','canceled'].includes(t.status)))addItem('▶','开始所选任务',()=>batchDownloadAction('start'));
    if(targets.some(t=>['running','queued','retry_wait','network_wait'].includes(t.status)))addItem('⏸','暂停所选任务',()=>batchDownloadAction('pause'));
    if(targets.some(t=>['queued','paused','retry_wait','failed','canceled'].includes(t.status)))addItem('⬆','优先置顶所选',()=>prioritizeSelectedDownloads());
    addSep();
    if(targets.every(t=>!['running','retry_wait','network_wait'].includes(t.status))){
      addItem('🧹','仅移除任务记录（保留文件）',()=>deleteDownloadsByIDs(ids,false));
      addItem('🗑','删除任务及本地文件…',()=>deleteDownloadsByIDs(ids,true),true);
    }
  }else{
    addHead(task.file_name||task.id);
    if(task.status==='completed'){
      const kind=dlKind(task.file_name);
      if(['video','image','audio'].includes(kind))addItem(kind==='image'?'👁':'▶',kind==='image'?'预览文件':'播放媒体',()=>previewCompletedTask(task));
      addItem('⬇','下载到本地设备',()=>downloadTaskToBrowser(task));
      addItem('↗','新窗口打开',()=>window.open(`/api/downloads/${enc(task.id)}/content`,'_blank','noopener'));
      addSep();
    }else if(['running','network_wait'].includes(task.status)){
      addItem('⏸','暂停下载',()=>downloadAction(task.id,'pause'));
      addItem('✕','取消下载',()=>downloadAction(task.id,'cancel'));
      addSep();
    }else if(['queued','retry_wait'].includes(task.status)){
      addItem('⬆','优先下载（插队置顶）',()=>prioritizeSingleTask(task.id));
      addItem('⏸','暂停任务',()=>downloadAction(task.id,'pause'));
      addItem('✕','取消下载',()=>downloadAction(task.id,'cancel'));
      addSep();
    }else if(task.status==='paused'){
      addItem('▶','继续下载',()=>downloadAction(task.id,'resume'));
      addItem('⬆','优先下载（插队置顶）',()=>prioritizeSingleTask(task.id));
      addItem('✕','取消下载',()=>downloadAction(task.id,'cancel'));
      addSep();
    }else if(['failed','canceled'].includes(task.status)){
      addItem('↻','重新下载',()=>downloadAction(task.id,'retry'));
      addItem('⬆','优先下载（插队置顶）',()=>prioritizeSingleTask(task.id));
      addSep();
    }
    addItem('📋','复制文件名',()=>copyText(task.file_name,'文件名'));
    if(task.target_path)addItem('📁','复制保存路径',()=>copyText(task.target_path,'保存路径'));
    const folder=taskSaveLabel(task);
    if(folder)addItem('📂','筛选同目录任务',()=>{state.downloadQuery=folder;if($('#dl-search'))$('#dl-search').value=folder;renderDownloads()});
    if(!['running','retry_wait','network_wait'].includes(task.status)){
      addSep();
      addItem('🧹','仅移除任务记录（保留文件）',()=>deleteDownloadsByIDs([task.id],false));
      addItem('🗑','删除任务及本地文件…',()=>deleteDownloadsByIDs([task.id],true),true);
    }
  }
  menu.classList.remove('hidden');
  const vw=globalThis.innerWidth||1280,vh=globalThis.innerHeight||800;
  const bg=$('#xl-ctx-backdrop');
  if(vw<=640){
    if(bg)bg.classList.remove('hidden');
    if(menu.style){menu.style.left='';menu.style.top=''}
  }else{
    if(bg)bg.classList.add('hidden');
    const rect=menu.getBoundingClientRect?.()||{width:230,height:260};
    const x=Math.max(8,Math.min((event?.clientX||0),vw-(rect.width||230)-8));
    const y=Math.max(8,Math.min((event?.clientY||0),vh-(rect.height||260)-8));
    if(menu.style){menu.style.left=x+'px';menu.style.top=y+'px'}
  }
}
async function prioritizeSingleTask(id){try{await api('/api/downloads/actions',{method:'POST',body:JSON.stringify({ids:[id],action:'prioritize'})});notice('已将任务置顶优先下载');await loadDownloads(true)}catch(e){notice('置顶失败：'+e.message,true)}}
async function deleteDownloadsByIDs(ids,defaultDeleteFiles=null){if(!ids.length)return;const idSet=new Set(ids),selected=state.downloads.filter(task=>idSet.has(task.id));if(selected.some(task=>['running','retry_wait','network_wait'].includes(task.status)))return notice('请先暂停或取消运行中的任务，再执行删除',true);const bytes=selected.reduce((sum,task)=>sum+(task.status==='completed'?task.expected_size||0:task.downloaded_bytes||0),0);const allCompleted=selected.length>0&&selected.every(task=>task.status==='completed');const checkedDefault=defaultDeleteFiles===null?!allCompleted:!!defaultDeleteFiles;const res=await confirmDialog({title:'删除下载任务',message:`确定移除所选 ${ids.length} 个下载任务吗？`,items:selected.map(task=>task.file_name),okText:'确定删除',checkbox:{label:`同时删除本地文件（释放约 ${fmtBytes(bytes)}，删除后不可恢复）`,checked:checkedDefault}});const confirmed=typeof res==='object'?res.confirmed:!!res,deleteFiles=typeof res==='object'?!!res.checked:checkedDefault;if(!confirmed)return;try{const result=await api('/api/downloads/actions',{method:'POST',body:JSON.stringify({ids,action:'delete',delete_files:deleteFiles})});for(const id of ids)state.selectedDownloads.delete(id);notice(deleteFiles?`已删除 ${result.updated} 个任务及本地文件`:`已移除 ${result.updated} 条任务记录（保留本地文件）`);await Promise.all([loadDownloads(true),loadDownloadFiles(true),loadMedia(true),loadConversation(true)])}catch(e){notice(e.message,true);await loadDownloads(true)}}
async function deleteSelectedDownloads(){return deleteDownloadsByIDs([...state.selectedDownloads])}
let downloadBatchBusy=false;
function renderDownloadActionResult(summary,errors=[]){
  const result=$('#download-action-result');result.replaceChildren(node('div',summary));
  if(!errors.length)return;
  const details=node('details'),list=node('ul',undefined,'download-error-list');
  details.append(node('summary',`查看 ${errors.length} 条失败明细`));
  for(const error of errors)list.append(node('li',error));
  details.append(list);result.append(details);
}
async function batchDownloadAction(action){
  if(downloadBatchBusy||!state.selectedDownloads.size)return;
  const ids=[...state.selectedDownloads],names=new Map(state.downloads.map(t=>[t.id,t.file_name]));downloadBatchBusy=true;renderDownloadSelectionSummary();$('#download-action-result').textContent='正在处理选中任务…';
  try{const r=await api('/api/downloads/actions',{method:'POST',body:JSON.stringify({ids,action})});
    const errors=(r.results||[]).filter(x=>x.error).map(x=>`${names.get(x.id)||x.id} [${x.id}]：${downloadErrorText(x.error)}`);
    const text=`${action==='pause'?'暂停':'开始'}：成功 ${r.updated} 个，无需变更 ${r.unchanged} 个，失败 ${r.failed} 个`;
    renderDownloadActionResult(text,errors);notice(text+(errors.length?'；请展开失败明细':''),r.failed>0);
  }catch(e){const text='操作结果未确认，请刷新后核对';renderDownloadActionResult(text,[e.message||'请求失败']);notice(text,true)}
  finally{downloadBatchBusy=false;await loadDownloads(true);renderDownloadSelectionSummary()}
}
async function downloadAction(id,action){try{await api(`/api/downloads/${enc(id)}/action`,{method:'POST',body:JSON.stringify({action})});await loadDownloads(true)}catch(e){notice(e.message,true)}}
function downloadRange(fromID,toID){const ids=visibleDownloads().map(task=>task.id),a=ids.indexOf(fromID),b=ids.indexOf(toID);if(a<0||b<0)return [toID];return ids.slice(Math.min(a,b),Math.max(a,b)+1)}
async function prioritizeSelectedDownloads(){if(downloadBatchBusy||!state.selectedDownloads.size)return;const order=visibleDownloads().map(task=>task.id).filter(id=>state.selectedDownloads.has(id));downloadBatchBusy=true;renderDownloadSelectionSummary();try{const r=await api('/api/downloads/actions',{method:'POST',body:JSON.stringify({ids:order,action:'prioritize'})});const text=`已置顶 ${r.updated} 个任务${r.unchanged?`，${r.unchanged} 个正在下载或已完成无需调整`:''}`;renderDownloadActionResult(text);notice(text)}catch(e){notice('置顶失败：'+e.message,true)}finally{downloadBatchBusy=false;await loadDownloads(true);renderDownloadSelectionSummary()}}
async function retryFailedDownloads(){const ids=failedDownloadIDs();if(!ids.length||downloadBatchBusy)return;state.selectedDownloads=new Set(ids);syncDownloadSelection();await batchDownloadAction('start')}
function renderDownloadOverview(o){if(!o)return;state.lastOverview=o;const c=o.counts||{},set=(id,v)=>{const el=$('#'+id);if(el)el.textContent=v};const bps=o.total_speed_bps||0,running=c.running||0,queued=(c.queued||0)+(c.retry_wait||0);set('ov-speed',fmtSpeed(bps));set('ov-running',String(running));set('ov-queued',String(queued));set('ov-network',String(c.network_wait||0));set('ov-failed',String((c.failed||0)+(c.canceled||0)+(c.blocked_source_changed||0)));set('ov-disk',o.disk_free_bytes!==undefined?`${fmtBytes(o.disk_free_bytes)} 可用`:'—');const disk=$('#ov-disk');if(disk&&o.disk_total_bytes!==undefined)disk.title=`共 ${fmtBytes(o.disk_total_bytes)}`;state.speedHistory=[...(state.speedHistory||[]),bps].slice(-24);renderStatusBar()}
function renderSparkline(){const line=$('#xl-spark-line'),area=$('#xl-spark-area');if(!line||!area)return;const hist=state.speedHistory||[];const W=112,H=20;if(!hist.length){line.setAttribute('points',`0,${H-1} ${W},${H-1}`);area.setAttribute('points',`0,${H} ${W},${H}`);return}const max=Math.max(1024,...hist);const pts=hist.map((v,i)=>{const x=hist.length===1?W:Math.round((i/(hist.length-1))*W*10)/10;const y=Math.round((H-2-(v/max)*(H-4))*10)/10;return `${x},${y}`});line.setAttribute('points',pts.join(' '));area.setAttribute('points',`0,${H} ${pts.join(' ')} ${W},${H}`)}
function renderStatusBar(){const o=state.lastOverview||{};const c=o.counts||{},bps=o.total_speed_bps||0,running=c.running||0,queued=(c.queued||0)+(c.retry_wait||0);const sp=$('#xl-sb-speed'),cnt=$('#xl-sb-counts'),dt=$('#xl-sb-disk-text'),db=$('#xl-sb-disk-bar'),dirEl=$('#xl-sb-dir-text');if(sp)sp.textContent=fmtSpeed(bps);if(cnt)cnt.textContent=`${running} 下载中 · ${queued} 排队`;if(dirEl)dirEl.textContent=state.dirs.error?'目录读取失败':state.dirs.root?selectedLabel(state.dirs):'默认目录';if(dt)dt.textContent=o.disk_free_bytes!==undefined?`剩余 ${fmtBytes(o.disk_free_bytes)}`:'—';if(db&&o.disk_total_bytes>0&&o.disk_free_bytes!==undefined){const usedPct=Math.max(2,Math.min(100,Math.round(((o.disk_total_bytes-o.disk_free_bytes)/o.disk_total_bytes)*100)));db.style.width=usedPct+'%'}const th=$('#xl-sb-throttle-text'),s=state.downloadSettings;if(th&&s)th.textContent=(s.speed_limit?`限速 ${fmtSpeed(s.speed_limit)}`:'全速下载')+` · ${s.max_concurrent}×${s.parallel_chunks}`;renderSparkline()}
async function startAllVisibleDownloads(){const ids=visibleDownloads().filter(t=>['paused','failed','canceled'].includes(t.status)).map(t=>t.id);if(!ids.length||downloadBatchBusy)return;state.selectedDownloads=new Set(ids);syncDownloadSelection();await batchDownloadAction('start')}
async function pauseAllVisibleDownloads(){const ids=visibleDownloads().filter(t=>['running','queued','retry_wait','network_wait'].includes(t.status)).map(t=>t.id);if(!ids.length||downloadBatchBusy)return;state.selectedDownloads=new Set(ids);syncDownloadSelection();await batchDownloadAction('pause')}
let overviewLoading=null;
async function loadDownloadOverview(){if(overviewLoading)return overviewLoading;overviewLoading=(async()=>{try{renderDownloadOverview(await api('/api/downloads/overview'))}catch(e){}finally{overviewLoading=null}})();return overviewLoading}
// While the downloads page is visible and something is transferring, refresh
// progress every 1.5 s; otherwise fall back to the global 5 s poll.
let fastDownloadTimer=0;
function scheduleFastDownloadPoll(){clearTimeout(fastDownloadTimer);if(document.hidden||state.view!=='downloads'||!state.downloads.some(task=>task.status==='running'))return;fastDownloadTimer=setTimeout(async()=>{if(document.hidden||state.view!=='downloads')return;await Promise.all([loadDownloads(),loadDownloadOverview()]);scheduleFastDownloadPoll()},1500)}
// ---- PC 桌面「新建下载任务」弹窗（单个下载 & 批量下载独立配置） ----
let directoryPickerCallback=null;
function loadRecentDirs(){try{const raw=JSON.parse(localStorage.getItem('td-recent-dirs')||'[]');return Array.isArray(raw)?raw.filter(x=>x&&typeof x.root==='string'):[]}catch(e){return []}}
function pushRecentDir(root,path){if(!root)return;const rel=path||'';const list=[{root,path:rel},...loadRecentDirs().filter(x=>!(x.root===root&&(x.path||'')===rel))].slice(0,5);try{localStorage.setItem('td-recent-dirs',JSON.stringify(list))}catch(e){}}
function formatDirTarget(root,path){if(!root)return '未加载下载目录';return path?`${rootShort(root)} / ${path}`:rootShort(root)}
function renderNewDownloadPath(){const nd=state.newDownload;if(!nd)return;const box=$('#nd-path-display');if(box){box.textContent=formatDirTarget(nd.root,nd.path);box.title=nd.root?(nd.path?`${nd.root}/${nd.path}`:nd.root):''}const hint=$('#nd-disk-hint');if(hint)hint.textContent=state.lastOverview?.disk_free_bytes!==undefined?`磁盘剩余 ${fmtBytes(state.lastOverview.disk_free_bytes)}`:'';const recent=loadRecentDirs().filter(x=>!state.dirs.roots.length||state.dirs.roots.includes(x.root));const wrap=$('#nd-recent-wrap'),cont=$('#nd-recent-dirs');if(wrap&&cont){cont.replaceChildren();wrap.hidden=!recent.length;for(const item of recent){const b=node('button',formatDirTarget(item.root,item.path),'chip');b.type='button';b.setAttribute('aria-pressed',String(item.root===nd.root&&(item.path||'')===(nd.path||'')));b.onclick=()=>{nd.root=item.root;nd.path=item.path||'';renderNewDownloadPath()};cont.append(b)}}}
function closeNewDownloadDialog(){const d=$('#new-download-dialog');if(d?.open)d.close();state.newDownload=null}
function renderNewDownloadBatch(){
  const nd=state.newDownload;if(!nd||nd.mode!=='batch')return;
  const pageItems=nd.pageItems||[],allCount=nd.allCount||0,allBytes=nd.allBytes||0;
  const pageBytes=pageItems.reduce((sum,it)=>sum+(it.size||0),0);
  const staleCount=Math.max(0,allCount-pageItems.length);
  const hasConflict=pageItems.length>0&&staleCount>0;
  if(nd.scope==='page'&&!pageItems.length&&allCount>0)nd.scope='all';
  const usePage=nd.scope==='page'&&pageItems.length>0;
  const shownItems=usePage?pageItems:(nd.allItems||[]);
  const count=usePage?pageItems.length:allCount;
  const bytes=usePage?pageBytes:allBytes;
  const banner=$('#nd-scope-banner');
  if(banner){
    banner.hidden=!hasConflict;
    if(hasConflict){
      if($('#nd-scope-hint'))$('#nd-scope-hint').textContent=`本会话另有 ${staleCount} 个其他页/筛选外历史勾选，默认仅下载当前页已选`;
      if($('#nd-scope-page')){$('#nd-scope-page').textContent=`仅当前页已选 (${pageItems.length})`;$('#nd-scope-page').setAttribute('aria-selected',String(usePage))}
      if($('#nd-scope-all')){$('#nd-scope-all').textContent=`本会话全部已选 (${allCount})`;$('#nd-scope-all').setAttribute('aria-selected',String(!usePage))}
      if($('#nd-clear-stale'))$('#nd-clear-stale').textContent=`清空其他 ${staleCount} 个历史勾选`;
    }
  }
  $('#nd-badge').textContent=`共 ${count} 个文件 · 约 ${fmtBytes(bytes)}`;
  $('#nd-batch-summary').textContent=usePage?`当前页已选 ${count} 个文件`:`本会话已选 ${count} 个文件`;
  $('#nd-batch-bytes').textContent=`共约 ${fmtBytes(bytes)}`;
  const list=$('#nd-batch-list');list.replaceChildren();
  for(const it of shownItems){
    const row=node('div','','xl-nd-batch-item');
    row.append(node('span',dlExt(it.file_name),'ext'),node('span',it.file_name,'nm'),node('span',fmtBytes(it.size),'sz'));
    if(usePage&&pageItems.length>1){
      const rm=node('button','✕','xl-nd-batch-rm');rm.type='button';rm.title='从本次下载中移除';
      rm.onclick=()=>{nd.pageItems=nd.pageItems.filter(x=>x.message_id!==it.message_id);renderNewDownloadBatch()};
      row.append(rm);
    }
    list.append(row);
  }
  const extra=count-shownItems.length;
  if(extra>0)list.append(node('div',`…另有 ${extra} 个已选文件`,'muted hint-12'));
  $('#nd-submit').textContent=`⬇ 立即下载（${count} 个）`;
  $('#nd-submit').disabled=count<=0;
}
async function clearStaleSelectionsKeepPage(){
  const nd=state.newDownload;if(!nd||nd.mode!=='batch')return;
  const keepIDs=(nd.pageItems||[]).map(x=>x.message_id);
  const stale=Math.max(0,(nd.allCount||0)-keepIDs.length);
  const btn=$('#nd-clear-stale');if(btn)btn.disabled=true;
  try{
    await api(`/api/accounts/${enc(nd.account)}/chats/${nd.chat}/selection`,{method:'POST',body:JSON.stringify({selected:false,q:'',types:[],topic_id:0,min_size:0,max_size:0})});
    if(keepIDs.length)await api(`/api/accounts/${enc(nd.account)}/chats/${nd.chat}/selection`,{method:'POST',body:JSON.stringify({selected:true,message_ids:keepIDs})});
    nd.allCount=keepIDs.length;nd.allItems=nd.pageItems;nd.allBytes=(nd.pageItems||[]).reduce((s,x)=>s+(x.size||0),0);nd.scope='page';
    renderNewDownloadBatch();
    invalidateSelectionReads();scheduleSelectionSummary(0);
    notice(`已清空 ${stale} 个历史残留勾选，仅保留当前 ${keepIDs.length} 个`);
  }catch(e){notice('清空历史勾选失败：'+e.message,true)}
  finally{if(btn)btn.disabled=false}
}
async function openNewDownloadModalBase(init){
  const dialog=$('#new-download-dialog');
  if(!dialog||typeof dialog.showModal!=='function')return false;
  if(!state.dirs.root&&!state.dirs.error)await loadDownloadDirectories(false,true);
  state.newDownload={...init,root:init.root||state.dirs.root||'',path:init.path??state.dirs.selected??''};
  const isSingle=state.newDownload.mode==='single';
  $('#nd-title').textContent=isSingle?'新建下载任务':'批量新建下载任务';
  $('#nd-single-box').classList.toggle('hidden',!isSingle);
  $('#nd-batch-box').classList.toggle('hidden',isSingle);
  const clearWrap=$('#nd-clear-sel-wrap');if(clearWrap)clearWrap.hidden=isSingle;
  if(isSingle){
    const m=state.newDownload.media;
    $('#nd-badge').textContent='单个文件';
    const ico=$('#nd-single-ico');ico.className='dl-ico '+dlKind(m.file_name);ico.replaceChildren(node('b',dlExt(m.file_name)));
    $('#nd-filename').value=m.file_name||'';
    $('#nd-single-meta').textContent=`${m.media_type||'媒体'} · ${fmtBytes(m.size)} · 消息 #${m.message_id}`;
    $('#nd-submit').textContent='⬇ 立即下载';
    $('#nd-submit').disabled=false;
  }else{
    renderNewDownloadBatch();
  }
  $('#nd-save-default').checked=false;
  $('#nd-start-now').checked=true;
  $('#nd-prioritize').checked=false;
  $('#nd-flat').checked=false;
  $('#nd-clear-sel').checked=true;
  try{$('#nd-jump-downloads').checked=localStorage.getItem('td-jump-dl')==='1'}catch(e){}
  renderNewDownloadPath();
  if(!dialog.open)dialog.showModal();
  if(isSingle)$('#nd-filename').focus?.();
  return true;
}
async function openSingleDownloadDialog(media){
  const account=media.account_id||state.account,chat=media.chat_id??state.chat;
  if(!account||chat===null)return notice('请先选择会话',true);
  const opened=await openNewDownloadModalBase({mode:'single',account,chat,media,count:1,bytes:media.size||0});
  if(!opened){
    try{const r=await api(`/api/accounts/${enc(account)}/chats/${chat}/downloads`,{method:'POST',body:JSON.stringify({message_ids:[media.message_id]})});notice(r.created?`已添加下载：${media.file_name}`:'该任务已在下载队列中');await loadDownloads(true)}catch(e){notice(e.message,true)}
  }
}
async function openBatchDownloadDialog(){
  const multi=isMultiChatMedia();
  if((!multi&&state.chat===null)||!state.account)return notice('请先选择会话并勾选要下载的媒体',true);
  const dialog=$('#new-download-dialog');
  if(!dialog||typeof dialog.showModal!=='function')return queueSelected();
  try{
    const pageItems=visibleSelectedMedia().map(m=>({chat_id:m.chat_id??state.chat,message_id:m.message_id,file_name:m.file_name,size:m.size||0,media_type:m.media_type||''}));
    const chats=activeMediaChatIDs();
    const qs=multi?(chats.length?`?preview=1&chats=${chats.join(',')}`:'?preview=1'):'?preview=1';
    const s=await api(multi?`/api/accounts/${enc(state.account)}/media/selection/summary${qs}`:`/api/accounts/${enc(state.account)}/chats/${state.chat}/selection/summary${qs}`);
    const allCount=s?.count||0;
    if(!allCount&&!pageItems.length){notice('没有选中媒体，请先勾选要下载的文件',true);return}
    const scope=pageItems.length>0?'page':'all';
    await openNewDownloadModalBase({mode:'batch',multiChat:multi,chats,scope,account:state.account,chat:state.chat,pageItems,allItems:s?.items||[],allCount:Math.max(allCount,pageItems.length),allBytes:s?.bytes||0});
  }catch(e){notice('读取已选媒体失败：'+e.message,true)}
}
async function submitNewDownload(){
  const nd=state.newDownload;if(!nd||queueBusy)return;
  if(!nd.root)return notice('请先选择有效的保存目录',true);
  const submitBtn=$('#nd-submit');queueBusy=true;if(submitBtn)submitBtn.disabled=true;
  const startNow=!!$('#nd-start-now').checked,prioritize=!!$('#nd-prioritize').checked,flat=!!$('#nd-flat').checked,saveAsDefault=!!$('#nd-save-default').checked,clearSel=nd.mode==='batch'&&!!$('#nd-clear-sel').checked,jump=!!$('#nd-jump-downloads').checked;
  try{localStorage.setItem('td-jump-dl',jump?'1':'0')}catch(e){}
  const payload={root:nd.root,directory:nd.path||'',save_as_default:saveAsDefault,flat,start_paused:!startNow,prioritize,clear_selection:clearSel};
  let endpoint=`/api/accounts/${enc(nd.account)}/chats/${nd.chat}/downloads`;
  if(nd.mode==='single'){
    payload.message_ids=[nd.media.message_id];
    const customName=$('#nd-filename').value.trim();
    if(customName)payload.file_name=customName;
  }else if(nd.multiChat){
    endpoint=`/api/accounts/${enc(nd.account)}/downloads`;
    if(nd.scope==='page'&&nd.pageItems?.length){
      payload.items=nd.pageItems.map(x=>({chat_id:x.chat_id,message_id:x.message_id}));
    }else if(Array.isArray(nd.chats)&&nd.chats.length){
      payload.chats=nd.chats;
    }
  }else if(nd.scope==='page'&&nd.pageItems?.length){
    payload.message_ids=nd.pageItems.map(x=>x.message_id);
  }
  try{
    const r=await api(endpoint,{method:'POST',body:JSON.stringify(payload)});
    pushRecentDir(nd.root,nd.path||'');
    const text=r.selected===0?'没有选中媒体':`添加完成：新增 ${r.created} 个${r.existing?`，已存在 ${r.existing} 个`:''}${!startNow?'（已暂停）':''}`;
    if($('#queue-result'))$('#queue-result').textContent=text;
    notice(text);
    closeNewDownloadDialog();
    if(saveAsDefault)await loadDownloadDirectories(true,true);
    await Promise.all([loadDownloads(true),loadDownloadOverview()]);
    if(clearSel){invalidateSelectionReads();loadVisibleConversation();scheduleSelectionSummary(0)}else scheduleSelectionSummary(0);
    if(jump){setDownloadView('queue');go('downloads')}
  }catch(e){notice('创建下载任务失败：'+e.message,true)}
  finally{queueBusy=false;if(submitBtn)submitBtn.disabled=false}
}
// ---- 下载目录：逐级按需懒加载 + 可点击面包屑 + 跨根预览；确认后才切换并持久化 ----
let directoryChildrenRequest=0;
function rootShort(root){const s=String(root||'');if(/^[A-Za-z]:\\?$/.test(s))return s.slice(0,2)+'\\';return s.split(/[\\/]/).filter(Boolean).pop()||(s||'下载根目录')}
function selectedLabel(d){return d.selected?`${rootShort(d.root)} / ${d.selected}`:rootShort(d.root)}
function ensureBrowseState(){if(!state.browse||typeof state.browse!=='object')state.browse={root:'',path:''};if(!Array.isArray(state.browse.items))state.browse.items=[];if(state.browse.writable===undefined)state.browse.writable=true;if(state.browse.filter===undefined)state.browse.filter=''}
async function loadDownloadDirectories(resetBrowse=false,silent=false){try{const data=await api('/api/download-directories',{headers:{'X-Directory-Mode':'roots'}});state.dirs={root:data.root||'',roots:data.roots||[],directories:data.directories||[],selected:data.selected||'',fnos:!!data.fnos,allowAnyRoot:!!data.allow_any_root,error:''};const visible=new Set(visibleDownloads().map(task=>task.id));state.selectedDownloads=new Set([...state.selectedDownloads].filter(id=>visible.has(id)));renderDownloads();if(downloadsLoading){downloadRequest++;downloadsAgain=true}renderDirectorySummary();const dialog=$('#directory-dialog');ensureBrowseState();if(!dialog.open){state.browse={root:state.dirs.root,path:state.dirs.selected,items:[],loading:false,error:'',writable:true,skipped:0,filter:''};return}if(resetBrowse||!state.browse.root||!state.dirs.roots.includes(state.browse.root)){state.browse={root:state.dirs.root,path:state.dirs.selected,items:[],loading:false,error:'',writable:true,skipped:0,filter:''}}renderDirectoryDialog();if(state.browse.root)loadDirectoryChildren(state.browse.root,state.browse.path)}catch(e){state.dirs={root:'',roots:[],directories:[],selected:'',error:e.message||'request failed'};state.browse={root:'',path:'',items:[],loading:false,error:e.message||'request failed',writable:false,skipped:0,filter:''};state.selectedDownloads.clear();renderDownloads();renderDirectorySummary();if($('#directory-dialog').open)renderDirectoryDialog();if(!silent)notice(e.message,true)}}
async function loadDirectoryChildren(root,relPath){
  ensureBrowseState();if(!root)return;
  const request=++directoryChildrenRequest;
  state.browse.root=root;state.browse.path=relPath||'';state.browse.loading=true;state.browse.error='';renderDirectoryDialog();
  const params=new URLSearchParams({root,path:relPath||''});
  try{
    const data=await api(`/api/download-directories/children?${params}`);
    if(request!==directoryChildrenRequest)return;
    if(data&&Array.isArray(data.items)){
      state.browse.root=data.root||root;state.browse.path=data.path||'';state.browse.items=data.items;state.browse.writable=data.writable!==false;state.browse.skipped=data.skipped_unreadable||0;state.browse.loading=false;state.browse.error='';
    }else{
      // Fallback for minimal test mocks that do not implement /children.
      state.browse.items=dirChildren(relPath||'').map(name=>({name,path:relPath?`${relPath}/${name}`:name,has_children:true,writable:true}));state.browse.writable=true;state.browse.skipped=0;state.browse.loading=false;state.browse.error='';
    }
    renderDirectoryDialog();
  }catch(e){
    if(request!==directoryChildrenRequest)return;
    state.browse.items=[];state.browse.loading=false;state.browse.error=e.message||'目录读取失败';renderDirectoryDialog();
  }
}
function renderDirectorySummary(){const el=$('#download-directory-summary');if(el)el.textContent=state.dirs.error?'下载目录读取失败':state.dirs.root?`${selectedLabel(state.dirs)}`:'未找到可用下载目录';const fnosBtn=$('#choose-fnos-directory');if(fnosBtn){const isFnos=state.dirs.fnos||(typeof window.chooseFnosDirectory==='function'&&!state.dirs.allowAnyRoot);fnosBtn.hidden=!isFnos&&!state.dirs.allowAnyRoot;fnosBtn.textContent=state.dirs.allowAnyRoot?'输入目录':'飞牛授权';fnosBtn.disabled=!!state.dirs.error}const authBtn=$('#directory-authorize-fnos');if(authBtn){const isFnos=state.dirs.fnos||(typeof window.chooseFnosDirectory==='function'&&!state.dirs.allowAnyRoot);authBtn.hidden=!isFnos&&!state.dirs.allowAnyRoot;authBtn.textContent=state.dirs.allowAnyRoot?'+ 添加本地目录路径':'+ 飞牛授权新目录'}const sel=$('#dl-root-filter');if(sel){const prev=state.downloadRootFilter||'all';sel.replaceChildren(new Option('全部目录','all'));for(const r of (state.dirs.roots||[]))sel.append(new Option(`📁 ${rootShort(r)}`,r));state.downloadRootFilter=(prev==='all'||(state.dirs.roots||[]).includes(prev))?prev:'all';sel.value=state.downloadRootFilter}renderStatusBar()}
function directoryWriteBlocked(){if(state.dirs.root&&!state.dirs.error)return false;notice('目录状态未成功加载，请刷新后重试',true);return true}
function dirChildren(rel){const prefix=rel?`${rel}/`:'';const seen=new Set();const out=[];for(const path of state.dirs.directories){if(!path.startsWith(prefix)||path===rel)continue;const rest=path.slice(prefix.length);const name=rest.split('/',1)[0];if(!name||seen.has(name))continue;seen.add(name);out.push(name)}return out.sort()}
function directoryDisplayPath(){ensureBrowseState();return state.browse.path?`${rootShort(state.browse.root)} / ${state.browse.path}`:rootShort(state.browse.root)}
function openDirectoryDialog(opts=null){directoryPickerCallback=opts?.onPick||null;ensureBrowseState();const initRoot=opts?.root||state.dirs.root,initPath=opts?.path??state.dirs.selected;state.browse={root:initRoot,path:initPath,items:[],loading:!!initRoot,error:'',writable:true,skipped:0,filter:''};const titleEl=$('#directory-dialog-title');if(titleEl)titleEl.textContent=directoryPickerCallback?'选择本次下载保存目录':'选择默认下载目录';const filterEl=$('#directory-filter');if(filterEl)filterEl.value='';const dialog=$('#directory-dialog');renderDirectoryDialog();if(!dialog.open)dialog.showModal();loadDownloadDirectories()}
function closeDirectoryDialog(){directoryChildrenRequest++;directoryPickerCallback=null;const dialog=$('#directory-dialog');if(dialog.open)dialog.close()}
function browseDirectory(root,relPath){ensureBrowseState();state.browse.filter='';const filterEl=$('#directory-filter');if(filterEl)filterEl.value='';loadDirectoryChildren(root,relPath||'')}
function renderDirectoryBreadcrumbs(){
  const nav=$('#directory-breadcrumbs');if(!nav)return;nav.replaceChildren();
  if(!state.browse.root)return;
  const segments=state.browse.path?state.browse.path.split('/').filter(Boolean):[];
  const addCrumb=(label,targetPath,isCurrent)=>{const b=node('button',label,`crumb-btn${isCurrent?' current':''}`);b.type='button';b.title=targetPath||state.browse.root;b.onclick=()=>browseDirectory(state.browse.root,targetPath);nav.append(b)};
  addCrumb(rootShort(state.browse.root),'',segments.length===0);
  let acc='';
  segments.forEach((seg,idx)=>{acc=acc?`${acc}/${seg}`:seg;nav.append(node('span','›','crumb-sep'));addCrumb(seg,acc,idx===segments.length-1)});
}
function renderDirectoryDialog(){
  ensureBrowseState();
  const roots=$('#directory-roots'),children=$('#directory-children');roots.replaceChildren();
  if(state.dirs.error)roots.append(node('span','目录读取失败；可关闭窗口后重试。','roots-empty'));
  else if(!state.dirs.roots.length)roots.append(node('span','尚未获得共享目录授权；请点击下方按钮授权。','roots-empty'));
  for(const root of state.dirs.roots){
    const isBrowsing=root===state.browse.root,isCurrent=root===state.dirs.root;
    const btn=node('button','',`dir-root-btn${isBrowsing?' browsing':''}`);btn.type='button';btn.title=root;
    btn.append(node('span','📁','dir-ico'),node('span',rootShort(root),'root-name'));
    if(isCurrent)btn.append(node('span','当前','dir-cur-badge'));
    btn.onclick=()=>browseDirectory(root,isCurrent?state.dirs.selected:'');
    roots.append(btn);
  }
  const display=directoryDisplayPath();
  $('#directory-crumb').textContent=state.browse.root?`当前位置：${display}`:'';
  renderDirectoryBreadcrumbs();
  const filter=(state.browse.filter||'').trim().toLowerCase();
  const allItems=state.browse.items||[];
  const shown=filter?allItems.filter(it=>String(it.name||'').toLowerCase().includes(filter)):allItems;
  const countEl=$('#directory-count');
  if(countEl){
    const skipped=state.browse.skipped||0;
    countEl.textContent=state.browse.loading?'读取子目录中…':filter?`匹配 ${shown.length} / ${allItems.length} 个子目录`:`共 ${allItems.length} 个子目录`+(skipped?`（已跳过 ${skipped} 个无权目录）`:'');
  }
  children.replaceChildren();
  if(state.dirs.error||state.browse.error){
    children.append(node('div',state.browse.error||state.dirs.error||'目录暂时无法读取','empty'));
  }else if(state.browse.loading){
    children.append(node('div','正在按层级加载目录…','empty'));
  }else if(!shown.length){
    children.append(node('div',filter?'没有匹配筛选条件的子目录':state.browse.path?'此目录下没有子目录':'该根目录下没有子目录','empty'));
  }else{
    for(const item of shown){
      const isSelected=state.browse.root===state.dirs.root&&item.path===state.dirs.selected;
      const row=node('button','',`dir-row${isSelected?' active':''}${item.writable===false?' readonly':''}`);
      row.type='button';row.setAttribute('role','option');row.title=item.path;
      row.append(node('span','📁','dir-ico'),node('span',item.name,'dir-name'));
      if(isSelected)row.append(node('span','当前生效','dir-cur-badge'));
      if(item.writable===false)row.append(node('span','只读','dir-ro-badge'));
      row.append(node('span',item.has_children?'打开 ›':'进入 ›','dir-open'));
      row.onclick=()=>browseDirectory(state.browse.root,item.path);
      children.append(row);
    }
  }
  const preview=$('#directory-target-preview');
  if(preview){
    preview.replaceChildren();
    if(state.browse.root){
      preview.append(document.createTextNode('将保存到：'),node('strong',display));
      if(state.browse.writable===false)preview.append(document.createTextNode('（只读）'));
    }
  }
  const blocked=!state.dirs.root||!!state.dirs.error,atRoot=!state.browse.path,readOnly=state.browse.writable===false;
  $('#directory-up').disabled=atRoot||blocked||state.browse.loading;
  $('#use-directory-root').disabled=blocked||readOnly;
  $('#use-directory').disabled=blocked||!state.browse.root||readOnly||state.browse.loading;
  $('#delete-directory-here').disabled=atRoot||blocked||readOnly||state.browse.loading;
  $('#new-directory-name').disabled=blocked;
  $('#create-directory-here').disabled=blocked;
}
async function switchDirectoryRoot(root){if(directoryWriteBlocked())return;browseDirectory(root,'')}
async function useBrowseDirectory(path){
  if(directoryWriteBlocked())return;
  ensureBrowseState();
  const targetRoot=state.browse.root||state.dirs.root,targetPath=path??state.browse.path;
  if(directoryPickerCallback){
    const cb=directoryPickerCallback;
    closeDirectoryDialog();
    cb({root:targetRoot,path:targetPath});
    return;
  }
  const payload=targetRoot&&targetRoot!==state.dirs.root?{root:targetRoot,path:targetPath}:{path:targetPath};
  try{
    await api('/api/download-directories/selection',{method:'PUT',body:JSON.stringify(payload)});
    pushRecentDir(targetRoot,targetPath);
    await loadDownloadDirectories(true);
    await loadDownloads(true);
    closeDirectoryDialog();
    notice(`默认下载目录已切换为：${targetPath?`${rootShort(targetRoot)} / ${targetPath}`:rootShort(targetRoot)}`);
  }catch(e){notice(e.message,true);await loadDownloadDirectories(true)}
}
function directoryUp(){ensureBrowseState();const p=state.browse.path;if(!p)return;const slash=p.lastIndexOf('/');browseDirectory(state.browse.root,slash<0?'':p.slice(0,slash))}
async function createDirectoryHere(){if(directoryWriteBlocked())return;ensureBrowseState();const name=$('#new-directory-name').value.trim();if(!name)return notice('请输入新目录名称',true);if(name==='.'||name==='..')return notice('目录名称无效',true);const path=state.browse.path?`${state.browse.path}/${name}`:name;try{const created=await api('/api/download-directories',{method:'POST',body:JSON.stringify({root:state.browse.root||state.dirs.root,path})});$('#new-directory-name').value='';notice(`已创建目录 ${name}`);browseDirectory(state.browse.root||state.dirs.root,created.path)}catch(e){notice(e.message,true)}}
async function deleteDirectoryHere(){if(directoryWriteBlocked())return;ensureBrowseState();const path=state.browse.path;if(!path)return;if(!await confirmDialog({title:'删除空目录',message:`仅能删除空目录。确定删除“${path}”吗？`,okText:'删除目录'}))return;try{await api('/api/download-directories',{method:'DELETE',body:JSON.stringify({root:state.browse.root||state.dirs.root,path})});notice(`已删除目录 ${path}`);const slash=path.lastIndexOf('/');browseDirectory(state.browse.root||state.dirs.root,slash<0?'':path.slice(0,slash))}catch(e){notice(e.message,true)}}
async function chooseFnosDownloadDirectory(){if(directoryWriteBlocked())return;if(state.dirs.allowAnyRoot){const raw=globalThis.prompt?.('请输入要添加并使用的本地文件夹完整路径（如 D:\\Downloads 或 /mnt/media）：',state.dirs.root||'');if(!raw||!raw.trim())return;try{const res=await api('/api/download-directories/roots',{method:'POST',body:JSON.stringify({path:raw.trim(),select:true,create:true})});await loadDownloadDirectories(true);await loadDownloads(true);if($('#directory-dialog').open&&res?.root)browseDirectory(res.root,'');notice(`已切换下载目录到 ${res?.root||raw.trim()}`)}catch(e){notice(e.message,true)}return}try{if(typeof window.chooseFnosDirectory!=='function')throw new Error('飞牛目录授权选择器仅在飞牛桌面可用');const root=await window.chooseFnosDirectory();await api('/api/download-directories/selection',{method:'PUT',body:JSON.stringify({root,path:''})});await loadDownloadDirectories(true);await loadDownloads(true);notice(`已切换下载目录到 ${rootShort(root)}；之后的新任务将保存到该目录`)}catch(e){notice(e.message,true)}}
let fileRequest=0;
async function loadDownloadFiles(force=false){const request=++fileRequest,root=state.dirs.root;try{const files=await readLocal('/api/download-files',force);if(request!==fileRequest||root!==state.dirs.root)return;state.files=files;const available=new Set(state.files.map(file=>file.path));state.selectedFiles=new Set([...state.selectedFiles].filter(path=>available.has(path)));renderDownloadFiles()}catch(e){if(request===fileRequest&&root===state.dirs.root)notice(e.message,true)}}
function renderDownloadFiles(){reconcileRows($('#download-file-list'),state.files,f=>JSON.stringify([state.dirs.root,f.path]),JSON.stringify,createFileRow,'当前下载目录中没有已完成文件');syncFileSelection()}
function createFileRow(file){const row=node('div','',`download-file-item${state.selectedFiles.has(file.path)?' selected':''}`);row.dataset.filePath=file.path;const cb=document.createElement('input');cb.type='checkbox';cb.checked=state.selectedFiles.has(file.path);cb.onchange=()=>{cb.checked?state.selectedFiles.add(file.path):state.selectedFiles.delete(file.path);syncFileSelection()};const details=node('button','', 'file-details');details.type='button';details.append(node('strong',file.name),node('span',`${file.path} · ${fmtBytes(file.size)}`,'meta'));details.onclick=()=>previewDownloadedFile(file);const remove=node('button','删除','danger');remove.type='button';remove.onclick=()=>deleteDownloadFiles([file.path]);row.append(cb,details,remove);return row}
function syncFileSelection(){for(const row of $('#download-file-list').children){const cb=row.querySelector('input[type="checkbox"]');if(!cb)continue;const selected=state.selectedFiles.has(row.dataset.filePath);cb.checked=selected;row.classList.toggle('selected',selected)}$('#download-file-summary').textContent=`${state.files.length} 个文件 · 已选 ${state.selectedFiles.size} 个`;$('#delete-selected-files').disabled=!state.selectedFiles.size}
function previewDownloadedFile(file){state.previewRequest++;state.previewContext=null;renderPreviewControls();const dialog=$('#media-preview'),content=$('#preview-content');releasePreviewContent();$('#preview-title').textContent=file.name;if((file.mime_type||'').startsWith('image/')){const image=document.createElement('img');image.src=file.url;image.alt=file.name;content.append(image)}else if((file.mime_type||'').startsWith('video/')){const video=document.createElement('video');video.src=file.url;video.controls=true;video.preload='metadata';content.append(video)}else if((file.mime_type||'').startsWith('audio/')){const audio=document.createElement('audio');audio.src=file.url;audio.controls=true;content.append(audio)}else{window.open(file.url,'_blank','noopener');return}dialog.showModal()}
async function deleteDownloadFiles(paths){if(!paths.length)return;const chosen=state.files.filter(file=>paths.includes(file.path));const bytes=chosen.reduce((sum,file)=>sum+(file.size||0),0);if(!await confirmDialog({title:'删除已下载文件',message:`确定永久删除所选 ${paths.length} 个已下载文件吗？此操作不可恢复${bytes?`，约释放 ${fmtBytes(bytes)}`:''}。`,items:chosen.map(file=>file.name),okText:'永久删除'}))return;try{const result=await api('/api/download-files',{method:'DELETE',body:JSON.stringify({paths})});state.selectedFiles.clear();const pending=result.cleanup_pending||0;notice(pending?`已从媒体库删除 ${result.deleted} 个文件，${pending} 个文件等待后台清理`:`已删除 ${result.deleted} 个文件`,pending>0);await Promise.all([loadDownloadFiles(true),loadDownloads(true),loadMedia(true),loadConversation(true)])}catch(e){notice(e.message,true)}}
const VIEWS=['conversation','media','downloads','devices','settings'];
function syncSidebarActive(){document.querySelectorAll('.nav-item[data-go]').forEach(b=>{const isMatch=b.dataset.go==='downloads'?(state.view==='downloads'&&(!b.dataset.dlTab||b.dataset.dlTab===state.downloadView)):b.dataset.go===state.view;if(isMatch)b.setAttribute('aria-current','page');else b.removeAttribute('aria-current')})}
function go(v,refresh=true){if(!VIEWS.includes(v))return;document.querySelectorAll('.view').forEach(s=>s.classList.toggle('active',s.id==='view-'+v));const changed=state.view!==v;state.view=v;syncSidebarActive();if(!changed)return;clearTimeout(conversationTimer);if(v!=='downloads')clearTimeout(fastDownloadTimer);if(!refresh)return;if(conversationVisible())resumeConversation();if(v==='devices')loadDevices();if(v==='downloads'){loadDownloadDirectories();loadDownloads();loadDownloadOverview();if(state.downloadView==='files')loadDownloadFiles()}if(v==='settings')loadProxies();if(v==='settings')loadDownloadTuning()}
function setDownloadView(view){state.downloadView=view;state.downloadRenderLimit=60;const files=view==='files';state.selectedDownloads.clear();$('#download-queue-view').classList.toggle('hidden',files);$('#download-files-view').classList.toggle('hidden',!files);if($('#dl-filter'))$('#dl-filter').hidden=view==='completed';for(const[k,id]of[['queue','download-queue-tab'],['completed','download-completed-tab'],['files','download-files-tab']]){$(`#${id}`).setAttribute('aria-selected',String(view===k))}syncSidebarActive();if(files)loadDownloadFiles();else renderDownloads()}
function setView(view){const conversation=view==='conversation';go(conversation?'conversation':'media');$('#conversation-tab').setAttribute('aria-selected',String(conversation));$('#media-tab').setAttribute('aria-selected',String(!conversation));renderMediaSummary()}
if($('#quick-login-account'))$('#quick-login-account').onclick=async()=>{const id=state.account||'primary';try{await api('/api/accounts',{method:'POST',body:JSON.stringify({id,label:id==='primary'?'主账号':id})});await loadAccounts();await selectAccount(id);await startQR()}catch(err){notice(err.message,true)}};
$('#show-account-form').onclick=()=>$('#account-form').classList.remove('hidden');$('#cancel-account').onclick=()=>$('#account-form').classList.add('hidden');
$('#create-device-pairing').onclick=createDevicePairing;
$('#account-form').onsubmit=async e=>{e.preventDefault();const form=e.currentTarget;const f=new FormData(form);const rawId=String(f.get('api_id')||'').trim(),rawHash=String(f.get('api_hash')||'').trim();if((rawId==='')!==(rawHash===''))return notice('自定义 API 凭据需同时填写 API ID 与 API Hash（留空则使用内置默认凭据）',true);const body={id:String(f.get('id')||'primary').trim()||'primary',label:String(f.get('label')||'主账号').trim()||'主账号',api_id:rawId?Number(rawId):0,api_hash:rawHash};try{await api('/api/accounts',{method:'POST',body:JSON.stringify(body)});form.reset();form.classList.add('hidden');await loadAccounts();await selectAccount(body.id);await startQR()}catch(err){notice(err.message,true)}};
// 代理列表只使用服务端脱敏结果；保存与建立连接是两个独立动作。
let proxyRequest=0,proxyBusy=false,proxyItems=[],proxyLoading=null,proxySignature='',proxyState='unknown',proxyMigration=false,proxyDirectProbe=null,proxyEditing='';
const proxyTesting=new Set();
function proxyButtonState(proxy){
  if(proxy.state==='error')return {text:'连接失败 · 重试',disabled:false};
  if(!proxy.active)return {text:'未连接 · 连接',disabled:false};
  return ({connected:{text:'已连接 · 断开',disabled:false},connecting:{text:'连接中 · 断开',disabled:false},error:{text:'连接失败 · 重试',disabled:false},enabled:{text:'已启用（未验证） · 断开',disabled:false}})[proxy.state]||{text:'未连接 · 连接',disabled:false};
}
function probeErrorText(code){return ({timeout:'连接超时',refused:'连接被拒绝',unreachable:'网络不可达',dns:'域名解析失败',auth_failed:'代理认证失败',invalid_proxy:'代理地址无效'})[code]||'无法连接 Telegram'}
function probeText(probe){if(!probe)return '';return probe.ok?`延迟 ${probe.latency_ms} ms`:`测速失败：${probeErrorText(probe.error)}`}
function proxyErrorText(message){const m=String(message||'');if(m.includes('in use'))return '该代理正在使用中，请先切换到其他代理或直连后再修改/删除';if(m.includes('already saved'))return '已存在相同地址的代理';if(m.includes('invalid proxy'))return '代理地址无效，请检查格式';if(m.includes('not found'))return '代理不存在，可能已被删除';if(m.includes('still stopping'))return '连接仍在关闭中，请稍后重试';return '应用代理操作失败，请稍后重试'}
function renderProxies(){
  const signature=JSON.stringify([proxyState,proxyMigration,proxyBusy,proxyEditing,[...proxyTesting],proxyDirectProbe,proxyItems.map(p=>[p.id,p.label,p.address,p.active,p.state,p.probe||null])]);
  if(signature===proxySignature)return;proxySignature=signature;
  $('#proxy-status').textContent=proxyMigration?'检测到不同旧代理，请点击下方连接按钮选择应用代理；不会自动选择。':`应用出站：${({direct:'直连',disconnected:'未连接',enabled:'已启用（未验证）',connecting:'连接中',connected:'已连接',error:'连接失败'})[proxyState]||'状态未知'}`;
  const directActive=proxyState==='direct'&&!proxyMigration,use=$('#proxy-direct-use'),test=$('#proxy-direct-test');
  use.textContent=directActive?'当前使用中':'使用直连';use.disabled=proxyBusy||directActive;
  test.textContent=proxyTesting.has('direct')?'测速中…':'测速';test.disabled=proxyTesting.has('direct');
  $('#proxy-direct-meta').textContent=probeText(proxyDirectProbe)||'所有账号直接连接 Telegram';
  $('#proxy-direct').classList?.toggle('active',directActive);
  const list=$('#proxy-list');list.replaceChildren();
  if(!proxyItems.length)list.append(node('div','尚未添加代理','empty'));
  for(const proxy of proxyItems){
    const row=node('div','',`proxy-item${proxy.active?' active':''}${proxyEditing===proxy.id?' editing':''}`),details=node('div','','proxy-details');
    details.append(node('strong',proxy.label||'代理'),node('span',proxy.address||'','meta'));
    if(proxy.probe)details.append(node('span',probeText(proxy.probe),`probe ${proxy.probe.ok?'ok':'bad'}`));
    const status=proxyButtonState(proxy),button=node('button',status.text,`btn sm${proxy.active&&proxy.state==='connected'?' proxy-connected':' primary'}`);
    button.type='button';button.disabled=proxyBusy||status.disabled;button.setAttribute('aria-label',`${proxy.label||'代理'}：${status.text}`);
    button.onclick=()=>connectProxy(proxy.id,proxy.active&&proxy.state!=='error'?'disconnect':'connect');
    const ops=node('div','','proxy-ops'),testing=proxyTesting.has(proxy.id);
    const probe=node('button',testing?'测速中…':'测速','btn sm');probe.type='button';probe.disabled=testing;probe.onclick=()=>testProxy(proxy.id);
    const edit=node('button','编辑','btn sm');edit.type='button';edit.disabled=proxyBusy;edit.onclick=()=>beginProxyEdit(proxy);
    const remove=node('button','删除','btn sm danger');remove.type='button';remove.disabled=proxyBusy||proxy.active;remove.title=proxy.active?'正在使用的代理不能删除，请先切换':'删除此代理';remove.onclick=()=>deleteProxy(proxy);
    ops.append(probe,edit,remove);row.append(details,button,ops);list.append(row);
  }
}
async function loadProxies(){
  if(proxyBusy||proxyLoading?.request===proxyRequest)return;
  const request=++proxyRequest;
  const controller=new AbortController(),loading={request,controller};proxyLoading=loading;
  const timeout=setTimeout(()=>controller.abort(),10000);
  try{const result=await api('/api/proxies',{signal:controller.signal});if(request!==proxyRequest)return;proxyItems=result.items||[];proxyState=result.state||'unknown';proxyMigration=!!result.migration_required;proxyDirectProbe=result.direct_probe||null;renderProxies()}
  catch(e){if(request!==proxyRequest)return;proxyItems=[];proxySignature='';$('#proxy-status').textContent='应用代理状态未知';$('#proxy-list').replaceChildren(node('div','代理状态读取失败，稍后自动重试','empty'))}
  finally{clearTimeout(timeout);if(proxyLoading===loading)proxyLoading=null}
}
async function connectProxy(proxyID,action='connect'){
  if(proxyBusy)return;
  proxyBusy=true;proxyRequest++;proxyLoading?.controller.abort();renderProxies();
  try{await api(`/api/proxies/${enc(proxyID)}/${action}`,{method:'POST'});notice(action==='disconnect'?'已断开，点击连接可重新启用':'已请求连接，状态以实际连接结果为准；被暂停的下载会自动继续')}
  catch(e){notice('应用代理操作失败，请稍后重试',true)}
  finally{proxyBusy=false;await loadProxies()}
}
async function testProxy(id){
  if(proxyTesting.has(id))return;
  proxyTesting.add(id);renderProxies();
  try{const p=await api(`/api/proxies/${enc(id)}/test`,{method:'POST'});notice(p.ok?`测速完成：延迟 ${p.latency_ms} ms`:`测速失败：${probeErrorText(p.error)}`,!p.ok)}
  catch(e){notice('测速请求失败，请稍后重试',true)}
  finally{proxyTesting.delete(id);proxyRequest++;proxyLoading?.controller.abort();await loadProxies();renderProxies()}
}
async function useDirectRoute(){
  if(proxyBusy)return;
  if(!await confirmDialog({title:'切换为直连',message:'切换后所有账号将不经代理直接连接 Telegram，当前连接会短暂中断；被暂停的下载会在切换成功后自动继续。',okText:'切换为直连',danger:false}))return;
  proxyBusy=true;proxyRequest++;proxyLoading?.controller.abort();renderProxies();
  try{await api('/api/proxies/direct',{method:'POST'});notice('已切换为直连')}
  catch(e){notice(proxyErrorText(e.message),true)}
  finally{proxyBusy=false;await loadProxies()}
}
async function deleteProxy(proxy){
  if(proxyBusy)return;
  if(!await confirmDialog({title:'删除代理',message:`确定删除代理“${proxy.label||proxy.address||'代理'}”吗？`,items:[proxy.address||''],okText:'删除'}))return;
  proxyBusy=true;proxyRequest++;proxyLoading?.controller.abort();renderProxies();
  try{await api(`/api/proxies/${enc(proxy.id)}`,{method:'DELETE'});if(proxyEditing===proxy.id)endProxyEdit();notice('代理已删除')}
  catch(e){notice(proxyErrorText(e.message),true)}
  finally{proxyBusy=false;await loadProxies()}
}
// Editing reuses the add form; the saved address is never sent back to the
// browser, so an empty address keeps it unchanged.
function beginProxyEdit(proxy){proxyEditing=proxy.id;$('#proxy-label').value=proxy.label||'';const url=$('#proxy-edit-url');url.value='';url.required=false;url.placeholder=`留空则保留原地址（${proxy.address||''}）`;const submit=$('#proxy-form').querySelector('[type="submit"]');if(submit)submit.textContent='保存修改';$('#proxy-edit-cancel').hidden=false;renderProxies();$('#proxy-label').focus?.()}
function endProxyEdit(){proxyEditing='';$('#proxy-label').value='';const url=$('#proxy-edit-url');url.value='';url.required=true;url.placeholder='socks5://host:1080';const submit=$('#proxy-form').querySelector('[type="submit"]');if(submit)submit.textContent='添加代理';$('#proxy-edit-cancel').hidden=true;renderProxies()}
$('#proxy-form').onsubmit=async e=>{
  e.preventDefault();const url=$('#proxy-edit-url').value.trim(),editing=proxyEditing;
  if(!url&&!editing)return notice('请输入代理地址',true);if(proxyBusy)return;
  const button=e.currentTarget.querySelector('[type="submit"]');proxyBusy=true;proxyRequest++;proxyLoading?.controller.abort();button.disabled=true;renderProxies();
  try{if(editing){await api(`/api/proxies/${enc(editing)}`,{method:'PUT',body:JSON.stringify({label:$('#proxy-label').value.trim(),proxy_url:url})});proxyBusy=false;endProxyEdit();notice('代理已更新')}
    else{await api('/api/proxies',{method:'POST',body:JSON.stringify({label:$('#proxy-label').value.trim(),proxy_url:url})});$('#proxy-edit-url').value='';$('#proxy-label').value='';notice('代理已添加，点击下方连接按钮启用')}}
  catch(err){notice(editing?proxyErrorText(err.message):'代理添加失败，请检查地址后重试',true)}
  finally{proxyBusy=false;button.disabled=false;await loadProxies()}
};
$('#proxy-edit-cancel').onclick=endProxyEdit;
$('#proxy-direct-use').onclick=useDirectRoute;$('#proxy-direct-test').onclick=()=>testProxy('direct');
setInterval(()=>{if(!document.hidden&&state.view==='settings'&&!proxyBusy)loadProxies()},3000);
$('#pause-selected-downloads').onclick=()=>batchDownloadAction('pause');
$('#start-selected-downloads').onclick=()=>batchDownloadAction('start');
$('#refresh-qr').onclick=startQR;$('#phone-form').onsubmit=async e=>{e.preventDefault();const form=e.currentTarget;const phone=new FormData(form).get('phone');try{await api(`/api/accounts/${enc(state.account)}/phone`,{method:'POST',body:JSON.stringify({phone})});form.reset();await refreshAccountState()}catch(err){notice(err.message,true)}};$('#code-form').onsubmit=async e=>{e.preventDefault();const form=e.currentTarget;const code=new FormData(form).get('code');try{await api(`/api/accounts/${enc(state.account)}/code`,{method:'POST',body:JSON.stringify({code})});form.reset();await refreshAccountState();if((await api(`/api/accounts/${enc(state.account)}/status`)).status==='authorized'){await api(`/api/accounts/${enc(state.account)}/chats/sync`,{method:'POST'});await loadChats()}}catch(err){notice(err.message,true)}};$('#password-form').onsubmit=async e=>{e.preventDefault();const form=e.currentTarget;const password=new FormData(form).get('password');try{await api(`/api/accounts/${enc(state.account)}/password`,{method:'POST',body:JSON.stringify({password})});form.reset();await refreshAccountState();await api(`/api/accounts/${enc(state.account)}/chats/sync`,{method:'POST'});await loadChats()}catch(err){notice(err.message,true)}};
let chatTimer;$('#chat-search').oninput=()=>{clearTimeout(chatTimer);chatTimer=setTimeout(loadChats,250)};$('#chat-kind').onchange=loadChats;$('#chat-archive').onchange=loadChats;$('#sync-chats').onclick=async()=>{if(!state.account)return notice('请选择账号',true);try{const r=await api(`/api/accounts/${enc(state.account)}/chats/sync`,{method:'POST'});notice(`同步 ${r.synced} 个会话`);await loadChats()}catch(e){notice(e.message,true)}};
$('#conversation-tab').onclick=()=>setView('conversation');$('#media-tab').onclick=()=>setView('media');$('#topic-filter').onchange=()=>{state.topic=Number($('#topic-filter').value)||0;state.offset=0;state.media=[];state.messageOffset=0;loadConversation();loadMedia()};const syncHideDownloadedChip=()=>{const chip=$('#media-hide-downloaded'),sel=$('#download-state');if(chip&&sel)chip.setAttribute('aria-pressed',String(sel.value==='false'))};const resetAndLoadMedia=()=>{syncHideDownloadedChip();state.offset=0;state.media=[];if($('#media-scroll'))$('#media-scroll').scrollTop=0;loadMedia()};if($('#media-hide-downloaded'))$('#media-hide-downloaded').onclick=()=>{const sel=$('#download-state');if(!sel)return;sel.value=sel.value==='false'?'':'false';resetAndLoadMedia()};$('#search-media').onclick=resetAndLoadMedia;$('#media-search').onkeydown=e=>{if(e.key==='Enter')resetAndLoadMedia()};for(const id of ['media-type','download-state','date-from','date-to']){if($('#'+id))$('#'+id).onchange=resetAndLoadMedia}
// 对话页内快速筛选与本页勾选
if($('#conv-media-only'))$('#conv-media-only').onclick=()=>{state.convMediaOnly=!state.convMediaOnly;$('#conv-media-only').setAttribute('aria-pressed',String(!!state.convMediaOnly));state.messageOffset=0;loadConversation(true)};
if($('#conv-hide-downloaded'))$('#conv-hide-downloaded').onclick=()=>{state.convHideDownloaded=!state.convHideDownloaded;$('#conv-hide-downloaded').setAttribute('aria-pressed',String(!!state.convHideDownloaded));state.messageOffset=0;loadConversation(true)};
let convQueryTimer=0;
if($('#conv-search'))$('#conv-search').oninput=e=>{state.convQuery=e.target.value||'';clearTimeout(convQueryTimer);convQueryTimer=setTimeout(()=>{state.messageOffset=0;loadConversation(true)},260)};
if($('#conv-select-page'))$('#conv-select-page').onclick=()=>setVisible(true);
// 媒体检索「对话多选勾选筛选器」
let pendingMediaChats=null;
function renderMediaChatPickerList(){
  const listEl=$('#media-chat-picker-list'),cntEl=$('#media-chat-picker-count');if(!listEl)return;
  const kw=($('#media-chat-picker-search')?.value||'').trim().toLowerCase();
  const chats=state.chats||[];
  const isAll=pendingMediaChats==='all';
  const pickedSet=new Set(isAll?chats.map(c=>c.id):(Array.isArray(pendingMediaChats)?pendingMediaChats:(state.chat!==null?[state.chat]:[])));
  listEl.replaceChildren();
  const filtered=kw?chats.filter(c=>(c.title||'').toLowerCase().includes(kw)||(c.username||'').toLowerCase().includes(kw)):chats;
  if(!filtered.length){listEl.append(node('div',chats.length?'无匹配对话':'请先在左侧同步会话列表','empty'));}
  for(const c of filtered){
    const lbl=node('label','','chat-multi-row');
    const cb=document.createElement('input');cb.type='checkbox';cb.checked=pickedSet.has(c.id);
    cb.onchange=()=>{
      if(cb.checked)pickedSet.add(c.id);else pickedSet.delete(c.id);
      pendingMediaChats=pickedSet.size===chats.length&&chats.length>1?'all':[...pickedSet];
      if(cntEl)cntEl.textContent=pendingMediaChats==='all'?`已全选全部 ${chats.length} 个对话`:`已勾选 ${pickedSet.size} 个对话`;
    };
    lbl.append(cb,node('span',`[${KIND_LABEL[c.kind]||'会话'}]`,'kind-tag'),node('span',c.title||`会话 #${c.id}`,'title-txt'));
    listEl.append(lbl);
  }
  if(cntEl)cntEl.textContent=isAll?`已全选全部 ${chats.length} 个对话`:`已勾选 ${pickedSet.size} 个对话`;
}
function closeMediaChatPicker(){const p=$('#media-chat-picker-panel'),b=$('#media-chat-picker-btn');if(p)p.classList.add('hidden');if(b)b.setAttribute('aria-expanded','false')}
if($('#media-chat-picker-btn'))$('#media-chat-picker-btn').onclick=async e=>{
  e.stopPropagation();
  const p=$('#media-chat-picker-panel');if(!p)return;
  const open=p.classList.contains('hidden');
  if(!open){closeMediaChatPicker();return}
  if(!(state.chats||[]).length&&state.account)await loadChats();
  pendingMediaChats=state.mediaChats==='all'?'all':(Array.isArray(state.mediaChats)?[...state.mediaChats]:(state.chat!==null?[state.chat]:[]));
  p.classList.remove('hidden');$('#media-chat-picker-btn').setAttribute('aria-expanded','true');
  renderMediaChatPickerList();
};
if($('#media-chat-picker-search'))$('#media-chat-picker-search').oninput=renderMediaChatPickerList;
if($('#media-chat-pick-all'))$('#media-chat-pick-all').onclick=()=>{pendingMediaChats='all';renderMediaChatPickerList()};
if($('#media-chat-pick-current'))$('#media-chat-pick-current').onclick=()=>{pendingMediaChats=state.chat!==null?[state.chat]:[];renderMediaChatPickerList()};
if($('#media-chat-pick-clear'))$('#media-chat-pick-clear').onclick=()=>{pendingMediaChats=[];renderMediaChatPickerList()};
if($('#media-chat-picker-apply'))$('#media-chat-picker-apply').onclick=()=>{
  if(Array.isArray(pendingMediaChats)&&pendingMediaChats.length===0)return notice('请至少勾选 1 个对话，或点击「全选全部对话」',true);
  if(Array.isArray(pendingMediaChats)&&pendingMediaChats.length===1&&pendingMediaChats[0]===state.chat)state.mediaChats=null;
  else state.mediaChats=pendingMediaChats;
  closeMediaChatPicker();syncMediaChatPickerLabel();
  state.selectionSummary=null;resetAndLoadMedia();scheduleSelectionSummary(200);
};if($('#media-page-size'))$('#media-page-size').onchange=e=>{state.limit=Number(e.target.value)||50;resetAndLoadMedia()};if($('#media-load-more'))$('#media-load-more').onclick=loadMoreMedia;if($('#media-back-top'))$('#media-back-top').onclick=()=>{if($('#media-scroll'))$('#media-scroll').scrollTop=0};if($('#download-load-more'))$('#download-load-more').onclick=()=>loadMoreDownloads(false);if($('#download-show-all'))$('#download-show-all').onclick=()=>loadMoreDownloads(true);document.querySelectorAll('#media-table th.sortable').forEach(th=>{const activate=()=>applyMediaSort(th.dataset.sortKey);th.onclick=activate;th.onkeydown=e=>{if(e.key==='Enter'||e.key===' '){e.preventDefault();activate()}}});initTheme();$('#select-visible').onclick=()=>setVisible(true);$('#select-matching').onclick=()=>setMatching(true);$('#clear-matching').onclick=()=>setMatching(false);$('#queue-selected').onclick=openBatchDownloadDialog;$('#older-messages').onclick=()=>{state.messageOffset+=state.messageLimit;loadConversation()};$('#latest-messages').onclick=()=>{state.scrollToLatest=true;state.messageOffset=0;loadConversation()};$('#prev-page').onclick=()=>{state.offset=Math.max(0,state.offset-state.limit);state.media=[];if($('#media-scroll'))$('#media-scroll').scrollTop=0;loadMedia()};$('#next-page').onclick=()=>{state.offset=state.offset+Math.max(state.limit,state.media.length);state.media=[];if($('#media-scroll'))$('#media-scroll').scrollTop=0;loadMedia()};
if($('#media-scroll')?.addEventListener){const ms=$('#media-scroll');ms.addEventListener('scroll',()=>{if($('#media-back-top'))$('#media-back-top').hidden=ms.scrollTop<360;if(state.view==='media'&&!state.mediaAppending&&state.offset+state.media.length<state.total&&ms.scrollHeight-ms.scrollTop-ms.clientHeight<=240)loadMoreMedia()})}
if(typeof IntersectionObserver==='function'&&$('#media-lazy-bar')&&$('#media-scroll')){const mediaLazyIO=new IntersectionObserver(entries=>{if(entries.some(e=>e.isIntersecting)&&state.view==='media'&&!state.mediaAppending&&state.offset+state.media.length<state.total)loadMoreMedia()},{root:$('#media-scroll'),rootMargin:'200px 0px'});mediaLazyIO.observe($('#media-lazy-bar'))}
const handleDlScroll=el=>{closeTaskContextMenu();if(state.view==='downloads'&&state.downloadView!=='files'&&visibleDownloads().length>(state.downloadRenderLimit||60)&&el.scrollHeight-el.scrollTop-el.clientHeight<=260)loadMoreDownloads(false)};
if($('#download-list')?.addEventListener)$('#download-list').addEventListener('scroll',()=>handleDlScroll($('#download-list')));
if($('#download-queue-view')?.addEventListener)$('#download-queue-view').addEventListener('scroll',()=>handleDlScroll($('#download-queue-view')));
if($('#download-directory-chip')){$('#download-directory-chip').onclick=()=>openDirectoryDialog();$('#download-directory-chip').onkeydown=e=>{if(e.key==='Enter'||e.key===' '){e.preventDefault();openDirectoryDialog()}}}
if($('#mobile-dl-filter-toggle'))$('#mobile-dl-filter-toggle').onclick=()=>{const v=$('#view-downloads');if(!v)return;const open=v.classList.toggle('dl-tools-open');$('#mobile-dl-filter-toggle').setAttribute('aria-expanded',String(open));if(open)$('#dl-search')?.focus?.()};
if($('#media-back-conv'))$('#media-back-conv').onclick=()=>{setView('conversation');if(state.chat===null)$('.conv')?.classList?.remove('mobile-chat-open')};
if($('#media-selection-queue'))$('#media-selection-queue').onclick=openBatchDownloadDialog;
if($('#media-selection-clear'))$('#media-selection-clear').onclick=async()=>{const pageItems=visibleSelectedMedia();if(pageItems.length&&state.account&&(state.chat!==null||isMultiChatMedia())){try{if(isMultiChatMedia())await api(`/api/accounts/${enc(state.account)}/media/selection`,{method:'POST',body:JSON.stringify({selected:false,items:pageItems.map(m=>({chat_id:m.chat_id,message_id:m.message_id}))})});else await api(`/api/accounts/${enc(state.account)}/chats/${state.chat}/selection`,{method:'POST',body:JSON.stringify({selected:false,message_ids:pageItems.map(m=>m.message_id)})});const pageKeys=new Set(pageItems.map(m=>`${m.chat_id??state.chat}:${m.message_id}`));for(const m of state.media)if(pageKeys.has(`${m.chat_id??state.chat}:${m.message_id}`))m.selected=false;invalidateSelectionReads();syncMediaSelection();scheduleSelectionSummary(0);notice(`已取消当前页 ${pageItems.length} 项勾选`)}catch(e){notice(e.message,true)}}else clearChatSelection()};$('#refresh-downloads').onclick=()=>Promise.all([loadDownloads(),loadDownloadDirectories(true),loadDownloadOverview(),loadDownloadFiles()]);$('#change-download-directory').onclick=()=>openDirectoryDialog();$('#choose-fnos-directory').onclick=chooseFnosDownloadDirectory;$('#select-all-downloads').onclick=()=>{state.selectedDownloads=new Set(visibleDownloads().map(task=>task.id));syncDownloadSelection()};$('#invert-download-selection').onclick=()=>{state.selectedDownloads=new Set(visibleDownloads().filter(task=>!state.selectedDownloads.has(task.id)).map(task=>task.id));syncDownloadSelection()};$('#delete-selected-downloads').onclick=deleteSelectedDownloads;$('#directory-up').onclick=directoryUp;$('#use-directory-root').onclick=()=>useBrowseDirectory('');$('#use-directory').onclick=()=>useBrowseDirectory();$('#delete-directory-here').onclick=deleteDirectoryHere;$('#create-directory-here').onclick=createDirectoryHere;$('#new-directory-name').onkeydown=e=>{if(e.key==='Enter')createDirectoryHere()};$('#download-queue-tab').onclick=()=>setDownloadView('queue');$('#download-completed-tab').onclick=()=>setDownloadView('completed');$('#download-files-tab').onclick=()=>setDownloadView('files');$('#select-all-files').onclick=()=>{state.selectedFiles=new Set(state.files.map(file=>file.path));syncFileSelection()};$('#invert-file-selection').onclick=()=>{state.selectedFiles=new Set(state.files.filter(file=>!state.selectedFiles.has(file.path)).map(file=>file.path));syncFileSelection()};$('#delete-selected-files').onclick=()=>deleteDownloadFiles([...state.selectedFiles]);$('#preview-previous').onclick=()=>navigatePreview('previous');$('#preview-next').onclick=()=>navigatePreview('next');$('#close-preview').onclick=closeMediaPreview;$('#media-preview').oncancel=e=>{e.preventDefault();closeMediaPreview()};
if($('#xl-start-all'))$('#xl-start-all').onclick=startAllVisibleDownloads;
if($('#xl-pause-all'))$('#xl-pause-all').onclick=pauseAllVisibleDownloads;
if($('#dl-root-filter'))$('#dl-root-filter').onchange=e=>{state.downloadRootFilter=e.target.value||'all';renderDownloads()};
if($('#dl-sort'))$('#dl-sort').onchange=e=>{state.downloadSort=e.target.value||'default';renderDownloads()};
if($('#topbar-new-download'))$('#topbar-new-download').onclick=()=>{if(state.chat!==null&&state.selectionSummary?.count>0)openBatchDownloadDialog();else{go('conversation');notice('请先在左侧选择会话，点击媒体「⬇ 下载」或勾选多个后点「批量下载」')}};
if($('#nd-close'))$('#nd-close').onclick=closeNewDownloadDialog;
if($('#nd-cancel'))$('#nd-cancel').onclick=closeNewDownloadDialog;
if($('#nd-submit'))$('#nd-submit').onclick=submitNewDownload;
if($('#nd-scope-page'))$('#nd-scope-page').onclick=()=>{if(state.newDownload){state.newDownload.scope='page';renderNewDownloadBatch()}};
if($('#nd-scope-all'))$('#nd-scope-all').onclick=()=>{if(state.newDownload){state.newDownload.scope='all';renderNewDownloadBatch()}};
if($('#nd-clear-stale'))$('#nd-clear-stale').onclick=clearStaleSelectionsKeepPage;
if($('#clear-all-selection'))$('#clear-all-selection').onclick=clearChatSelection;
if($('#nd-browse-dir'))$('#nd-browse-dir').onclick=()=>openDirectoryDialog({root:state.newDownload?.root,path:state.newDownload?.path,onPick:({root,path})=>{if(!state.newDownload)return;state.newDownload.root=root;state.newDownload.path=path;renderNewDownloadPath()}});
if($('#new-download-dialog'))$('#new-download-dialog').onclick=e=>{if(e.target===$('#new-download-dialog'))closeNewDownloadDialog()};
if($('#xl-sb-dir'))$('#xl-sb-dir').onclick=()=>openDirectoryDialog();
if($('#xl-sb-throttle'))$('#xl-sb-throttle').onclick=()=>{const pop=$('#xl-throttle-pop');if(!pop)return;const opening=pop.classList.contains('hidden');pop.classList.toggle('hidden',!opening);$('#xl-sb-throttle').setAttribute('aria-expanded',String(opening));if(opening)loadDownloadTuning()};
if($('#xl-throttle-close'))$('#xl-throttle-close').onclick=()=>{$('#xl-throttle-pop')?.classList.add('hidden');$('#xl-sb-throttle')?.setAttribute('aria-expanded','false')};
if($('#xl-pop-more'))$('#xl-pop-more').onclick=()=>{$('#xl-throttle-pop')?.classList.add('hidden');go('settings')};
document.querySelectorAll('#xl-speed-presets [data-speed-bps]').forEach(btn=>{btn.onclick=async()=>{const bps=Number(btn.dataset.speedBps)||0;const s=state.downloadSettings||{max_concurrent:2,parallel_chunks:4};try{renderDownloadTuning(await api('/api/settings/download',{method:'PUT',body:JSON.stringify({max_concurrent:s.max_concurrent,parallel_chunks:s.parallel_chunks,speed_limit:bps})}));notice(bps?`已限速 ${fmtSpeed(bps)}`:'已切换为全速下载')}catch(e){notice('限速设置失败：'+e.message,true)}}});
if($('#xl-pop-apply'))$('#xl-pop-apply').onclick=async()=>{const mb=Number($('#xl-pop-speed').value.trim()||0);if(!Number.isFinite(mb)||mb<0)return notice('限速必须是非负数字',true);try{renderDownloadTuning(await api('/api/settings/download',{method:'PUT',body:JSON.stringify({max_concurrent:Number($('#xl-pop-concurrent').value)||2,parallel_chunks:Number($('#xl-pop-parallel').value)||4,speed_limit:Math.round(mb*1048576)})}));$('#xl-throttle-pop')?.classList.add('hidden');notice('下载限速与并发已立即生效')}catch(e){notice('设置失败：'+e.message,true)}};
document.addEventListener('click',e=>{const wrap=$('.xl-throttle-wrap'),pop=$('#xl-throttle-pop');if(pop&&!pop.classList.contains('hidden')&&wrap&&!wrap.contains(e.target)){pop.classList.add('hidden');$('#xl-sb-throttle')?.setAttribute('aria-expanded','false')}const chatWrap=$('#media-chat-picker-wrap'),chatPop=$('#media-chat-picker-panel');if(chatPop&&!chatPop.classList.contains('hidden')&&chatWrap&&!chatWrap.contains(e.target))closeMediaChatPicker();const ctx=$('#xl-ctx-menu');if(ctx&&!ctx.classList.contains('hidden')&&!ctx.contains(e.target))closeTaskContextMenu()});
if($('#xl-ctx-backdrop'))$('#xl-ctx-backdrop').onclick=closeTaskContextMenu;
if($('#mobile-chat-back'))$('#mobile-chat-back').onclick=()=>$('.conv')?.classList?.remove('mobile-chat-open');
if($('#media-filter-toggle'))$('#media-filter-toggle').onclick=()=>{const f=$('#media-filters');if(!f)return;const open=f.classList.toggle('filters-open');$('#media-filter-toggle').setAttribute('aria-expanded',String(open));$('#media-filter-toggle').textContent=open?'收起筛选 ▴':'筛选 ▾'};
document.addEventListener('keydown',e=>{if(e.key==='Escape')closeTaskContextMenu()});
if($('#download-list')?.addEventListener)$('#download-list').addEventListener('scroll',closeTaskContextMenu);
if(globalThis.addEventListener)globalThis.addEventListener('resize',closeTaskContextMenu);
$('#directory-dialog').onclick=e=>{if(e.target===$('#directory-dialog'))closeDirectoryDialog()};$('#close-directory-dialog').onclick=closeDirectoryDialog;$('#cancel-directory-dialog').onclick=closeDirectoryDialog;$('#directory-refresh').onclick=()=>{loadDownloadDirectories();if(state.browse?.root)loadDirectoryChildren(state.browse.root,state.browse.path)};$('#directory-authorize-fnos').onclick=chooseFnosDownloadDirectory;$('#directory-filter').oninput=()=>{ensureBrowseState();state.browse.filter=$('#directory-filter').value;renderDirectoryDialog()};
$('#media-preview').onclick=e=>{if(e.target===$('#media-preview'))closeMediaPreview()};document.addEventListener('keydown',e=>{if(!$('#media-preview').open||['INPUT','TEXTAREA','SELECT'].includes(document.activeElement?.tagName))return;if(e.key==='ArrowLeft')navigatePreview('previous');if(e.key==='ArrowRight')navigatePreview('next');if(e.key===' '){const video=$('#preview-content video');if(video){e.preventDefault();video.paused?video.play():video.pause()}}});
// Ctrl/Cmd+K focuses global search from anywhere.
document.addEventListener('keydown',e=>{if((e.ctrlKey||e.metaKey)&&String(e.key).toLowerCase()==='k'){e.preventDefault();const input=$('#global-search');input.focus();input.select?.()}});
$('#dl-search').oninput=()=>{clearTimeout(state.downloadQueryTimer);state.downloadQueryTimer=setTimeout(()=>{state.downloadQuery=$('#dl-search').value;setDownloadFilter(state.downloadFilter||'all')},200)};
document.querySelectorAll('#dl-filter [data-dl-filter]').forEach(c=>{c.onclick=()=>setDownloadFilter(c.dataset.dlFilter)});
$('#prioritize-selected-downloads').onclick=prioritizeSelectedDownloads;$('#retry-failed-downloads').onclick=retryFailedDownloads;
$('#selection-bar-queue').onclick=openBatchDownloadDialog;$('#selection-bar-clear').onclick=clearChatSelection;
// Runtime download tuning (settings page + bottom desktop status bar popover).
function renderDownloadTuning(s){if(!s)return;state.downloadSettings=s;$('#ds-concurrent').value=String(s.max_concurrent);const parallel=$('#ds-parallel');if(![...(parallel.options||[])].some(o=>o.value===String(s.parallel_chunks)))parallel.append(new Option(String(s.parallel_chunks),String(s.parallel_chunks)));parallel.value=String(s.parallel_chunks);const limit=s.speed_limit||0,unit=limit&&limit%1048576!==0?1024:1048576;$('#ds-speed-unit').value=String(unit);$('#ds-speed').value=limit?String(Math.round(limit/unit*100)/100):'';$('#ds-status').textContent=`当前：同时 ${s.max_concurrent} 个文件 × 每文件 ${s.parallel_chunks} 块，${limit?'限速 '+fmtSpeed(limit):'不限速'}`;if($('#xl-pop-concurrent'))$('#xl-pop-concurrent').value=String(s.max_concurrent);if($('#xl-pop-parallel'))$('#xl-pop-parallel').value=String(s.parallel_chunks);if($('#xl-pop-speed'))$('#xl-pop-speed').value=limit?String(Math.round(limit/1048576*100)/100):'';document.querySelectorAll('#xl-speed-presets [data-speed-bps]').forEach(btn=>btn.setAttribute('aria-pressed',String(Number(btn.dataset.speedBps)===limit)));renderStatusBar()}
async function loadDownloadTuning(){try{renderDownloadTuning(await api('/api/settings/download'))}catch(e){$('#ds-status').textContent='下载设置读取失败'}}
$('#download-settings-form').onsubmit=async e=>{e.preventDefault();const raw=$('#ds-speed').value.trim(),value=raw?Number(raw):0;if(!Number.isFinite(value)||value<0)return notice('限速必须是非负数字',true);const body={max_concurrent:Number($('#ds-concurrent').value),parallel_chunks:Number($('#ds-parallel').value),speed_limit:Math.round(value*Number($('#ds-speed-unit').value))};const button=e.currentTarget.querySelector('[type="submit"]');if(button)button.disabled=true;try{renderDownloadTuning(await api('/api/settings/download',{method:'PUT',body:JSON.stringify(body)}));notice('下载设置已保存并立即生效')}catch(err){notice('下载设置保存失败：'+err.message,true)}finally{if(button)button.disabled=false}};
$('#logout').onclick=async()=>{try{await api('/api/auth/logout',{method:'POST'});location.replace('/login.html')}catch(e){notice(e.message,true)}};
function clearSizeFilterError(){for(const id of ['min-size','max-size']){const el=$('#'+id);if(el)el.classList.remove('invalid')}}function markSizeFilterError(){for(const id of ['min-size','max-size']){const el=$('#'+id);if(el)el.classList.add('invalid')}}function syncMediaSortHeaders(){document.querySelectorAll('#media-table th.sortable').forEach(th=>{const active=th.dataset.sortKey===state.sort;th.setAttribute('aria-sort',active?(state.sortDir==='asc'?'ascending':'descending'):'none')})}function applyMediaSort(key){if(!key)return;if(state.sort===key){if(state.sortDir==='desc'){state.sortDir='asc'}else{state.sort='date';state.sortDir='desc'}}else{state.sort=key;state.sortDir='desc'}state.offset=0;state.media=[];if($('#media-scroll'))$('#media-scroll').scrollTop=0;syncMediaSortHeaders();loadMedia()}function initTheme(){const KEY='td-theme';let saved=null;try{saved=localStorage.getItem(KEY)}catch(e){}const root=document.documentElement;const apply=t=>{root.setAttribute('data-theme',t);const btn=$('#theme-toggle');if(!btn)return;const light=t==='light';btn.querySelector('.dot').textContent=light?'☀':'☾';$('#theme-label').textContent=light?'亮色':'深色';btn.title=light?'切换到深色主题':'切换到亮色主题'};apply(saved==='light'||saved==='dark'?saved:'dark');const btn=$('#theme-toggle');if(!btn)return;btn.onclick=()=>{const next=root.getAttribute('data-theme')==='light'?'dark':'light';apply(next);try{localStorage.setItem(KEY,next)}catch(e){}}}let globalPollBusy=false;
async function pollGlobal(){if(document.hidden||globalPollBusy)return;globalPollBusy=true;try{await Promise.all([health(),refreshAccountState(),loadDownloads(),state.view==='downloads'&&(!state.dirs.root||state.dirs.error)?loadDownloadDirectories(false,true):Promise.resolve(),loadDownloadOverview(),state.view==='downloads'&&state.downloadView==='files'?loadDownloadFiles():Promise.resolve()]);updateNavCounts()}finally{globalPollBusy=false}}
async function bootstrap(){const session=await api('/api/auth/session');csrfToken=session.csrf_token;$('#logout').classList.toggle('hidden',!session.auth_enabled);await Promise.all([health(),loadAccounts(),loadDownloads(),loadDownloadOverview(),loadDownloadTuning()]);setInterval(pollGlobal,5000)}
/* ===================== 设计稿形态 · 界面路由与全局搜索 ===================== */
const KIND_LABEL={channel:'频道',group:'群组',user:'私聊',topic:'话题'};
function kvRow(k,v){const wrap=node('div','','kv');wrap.append(node('dt',k),node('dd',String(v)));return wrap}
function fmtCount(n){const v=Number(n)||0;if(v>=1000)return (v>=10000?Math.round(v/1000):(v/1000).toFixed(1)).replace(/\.0$/,'')+'k';return String(v)}
function updateNavCounts(){const set=(id,val)=>{const el=$(`#${id}`);if(!el)return;el.textContent=val;el.dataset.zero=(val==='0'||val==='–')?'1':'0'};const all=state.downloads||[];const active=all.filter(t=>t.status!=='completed').length,completed=all.filter(t=>t.status==='completed').length;set('nav-cnt-chats',fmtCount((state.chats||[]).length));set('nav-cnt-media',fmtCount(state.total));set('nav-cnt-downloads',fmtCount(active));set('nav-cnt-completed',fmtCount(completed));if(state.files&&state.files.length)set('nav-cnt-files',fmtCount(state.files.length));set('nav-cnt-devices',fmtCount((state.devices||[]).length));syncDownloadTabLabels()}

/* 侧栏导航（支持直接跳转「正在下载 / 已完成」，手机端再次点「对话」可返回会话列表） */
document.querySelectorAll('.nav-item[data-go]').forEach(b=>{b.onclick=()=>{if(b.dataset.go==='downloads'&&b.dataset.dlTab){setDownloadView(b.dataset.dlTab);go('downloads')}else if(b.dataset.go==='conversation'&&state.view==='conversation'&&(globalThis.innerWidth||1280)<=900){$('.conv')?.classList?.remove('mobile-chat-open')}else go(b.dataset.go)}});

/* 会话类型快捷筛选 */
document.querySelectorAll('.chips [data-chat-kind]').forEach(c=>{c.onclick=()=>{document.querySelectorAll('.chips [data-chat-kind]').forEach(x=>x.setAttribute('aria-pressed',String(x===c)));$('#chat-kind').value=c.dataset.chatKind;loadChats()}});

/* 主题：顶栏按钮与设置页分段控件双向同步 */
function currentTheme(){return document.documentElement.getAttribute('data-theme')==='light'?'light':'dark'}
function syncThemeUI(){const t=currentTheme();document.querySelectorAll('#settings-theme button').forEach(b=>b.setAttribute('aria-selected',String(b.dataset.themeSet===t)))}
document.querySelectorAll('#settings-theme button').forEach(b=>{b.onclick=()=>{if(currentTheme()!==b.dataset.themeSet)$('#theme-toggle').click();syncThemeUI()}});
$('#theme-toggle').addEventListener('click',syncThemeUI);
syncThemeUI();

/* 设置页同步会话 / 预览层关闭 */
if($('#sync-chats-settings'))$('#sync-chats-settings').onclick=()=>loadChats();
if($('#close-preview-foot'))$('#close-preview-foot').onclick=closeMediaPreview;

function navigateSearchResult(it){
  if(!it.account_id||it.chat_id===undefined)return notice('搜索结果缺少会话身份，请重新搜索',true);
  if(state.account!==it.account_id)selectAccount(it.account_id);
  if(it.kind==='media')$('#media-search').value=it.title;
  go(it.kind==='media'?'media':'conversation',false);
  selectChat({id:it.chat_id,title:it.kind==='chat'?it.title:it.sub,kind:it.chat_kind||''});
}
/* 全局搜索 */
(function initGlobalSearch(){
  const input=$('#global-search');if(!input)return;
  const panel=node('div','','gsearch-panel hidden');panel.id='gsearch-panel';input.parentNode.append(panel);
  let timer=null,last=[],generation=0,loading=null;
  function close(){clearTimeout(timer);generation++;loading?.controller.abort();loading=null;panel.classList.add('hidden')}
  function group(title,items,onPick){if(!items||!items.length)return;const h=node('div',title,'gsearch-group');panel.append(h);for(const it of items){const row=node('button',it.title,'gsearch-item');row.type='button';const sub=node('span',it.kind==='download'?dlStatusLabel(it.sub||''):it.sub||'','gsearch-sub');row.append(sub);row.onclick=()=>{close();onPick(it)};row.onkeydown=e=>moveFocus(e,row);panel.append(row)}}
  // Arrow keys walk the result list; Escape returns to the input.
  function moveFocus(e,from){const items=[...panel.querySelectorAll('.gsearch-item')];if(!items.length)return;let i=items.indexOf(from);if(e.key==='ArrowDown'){e.preventDefault();items[Math.min(items.length-1,i+1)].focus()}else if(e.key==='ArrowUp'){e.preventDefault();if(i<=0)input.focus();else items[i-1].focus()}else if(e.key==='Escape'){e.preventDefault();close();input.focus()}}
  function render(data){
    panel.replaceChildren();last=data.results||[];
    if(!last.length){panel.append(node('div','没有匹配结果','gsearch-empty'));panel.classList.remove('hidden');return}
    const chats=last.filter(r=>r.kind==='chat'),media=last.filter(r=>r.kind==='media'),tasks=last.filter(r=>r.kind==='download');
    group('会话',chats,navigateSearchResult);
    group('媒体文件',media,navigateSearchResult);
    group('下载任务',tasks,it=>{setDownloadView(it.sub==='completed'?'completed':'queue');go('downloads')});
    panel.classList.remove('hidden');
  }
  async function run(){
    const q=input.value.trim();if(!q){close();return}if(loading?.q===q)return loading.promise;
    loading?.controller.abort();const request=++generation,current={q,controller:new AbortController()};loading=current;
    current.promise=(async()=>{try{const data=await api(`/api/search?q=${encodeURIComponent(q)}&limit=8`,{signal:current.controller.signal});if(request===generation&&q===input.value.trim())render(data)}catch(e){if(request!==generation||q!==input.value.trim()||e.name==='AbortError')return;panel.replaceChildren(node('div',`搜索失败：${e.message}`,'gsearch-empty'));panel.classList.remove('hidden')}finally{if(loading===current)loading=null}})();
    return current.promise;
  }
  input.addEventListener('input',()=>{close();if(input.value.trim())timer=setTimeout(run,260)});
  input.addEventListener('focus',()=>{if(input.value.trim())run()});
  input.addEventListener('keydown',e=>{if(e.key==='Escape'){e.preventDefault();close()}if(e.key==='Enter'){e.preventDefault();clearTimeout(timer);run()}if(e.key==='ArrowDown'&&!panel.classList.contains('hidden')){const first=panel.querySelector('.gsearch-item');if(first){e.preventDefault();first.focus()}}});
  document.addEventListener('click',e=>{if(!input.parentNode.contains(e.target))close()});
})();

go('conversation');
bootstrap().catch(e=>notice(e.message,true));
