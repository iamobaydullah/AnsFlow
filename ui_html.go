package main

const indexHTML = `<!doctype html>
<html><head><meta charset="utf-8"><title>AnsFlow Settings</title>
<style>
body{background:#0b0b0d;color:#eee;font-family:Segoe UI,Arial,sans-serif;margin:0;padding:24px;max-width:880px;margin:auto}
h1{font-size:26px} h2{font-size:17px;margin:28px 0 10px;color:#00e5c7;text-transform:uppercase;letter-spacing:.06em}
.card{background:#17181c;border:1px solid #2a2b31;border-radius:12px;padding:16px;margin:10px 0}
.row{display:flex;align-items:center;gap:12px;padding:10px 12px;background:#1e1f24;border-radius:10px;margin:6px 0}
.row .name{flex:1}
button{background:#24252c;color:#eee;border:1px solid #3a3b44;border-radius:9px;padding:8px 14px;cursor:pointer;font-size:14px}
button:hover{border-color:#00e5c7}
button.primary{background:#00bfa5;color:#00251f;font-weight:600;border:none}
input,select{background:#101116;color:#eee;border:1px solid #3a3b44;border-radius:8px;padding:8px;font-size:14px}
label{display:block;margin:10px 0 4px;color:#bbb;font-size:13px}
.grid{display:grid;grid-template-columns:1fr 1fr;gap:12px}
.muted{color:#999;font-size:13px}
.ok{color:#4ade80}.bad{color:#f87171}
#picker{position:fixed;inset:0;background:rgba(0,0,0,.7);display:none;align-items:center;justify-content:center}
#pickerBox{background:#101116;border:1px solid #333;border-radius:14px;width:min(560px,92vw);max-height:84vh;overflow:auto;padding:18px}
.cat{color:#00e5c7;text-transform:uppercase;font-size:13px;letter-spacing:.08em;margin:16px 0 6px}
.act{display:flex;gap:10px;align-items:center;width:100%;text-align:left;margin:5px 0;padding:11px 12px;background:#1e1f24}
.dots{color:#888;letter-spacing:2px}
.clip{white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
</style></head><body>
<h1>AnsFlow <span class="muted" id="ver"></span></h1>
<div class="card" id="updateCard">
<b>Update</b> <span class="muted" id="updateInfo">Manual check only - no auto check. The latest setup comes from GitHub.</span>
<p><button onclick="checkUpdate()">Update check</button>
<button class="primary" id="installBtn" style="display:none" onclick="installUpdate()">Install update</button></p>
</div>
<div class="card" id="status">Loading…</div>

<h2>Flow Setup</h2>
<div class="card">
<div class="grid">
<div><label>This PC name</label><input id="pcName" style="width:92%"></div>
<div><label>This PC is on the</label>
<select id="side"><option value="left">Left</option><option value="right">Right</option></select></div>
<div><label>Pair code (same code on both PCs)</label><input id="pairCode" style="width:92%" placeholder="e.g. 482913"></div>
<div><label>Other PC</label><select id="peerId" style="width:96%"></select></div>
</div>
<div class="grid">
<div><label>Mouse channel on this PC (0 = auto)</label><input id="mThis" type="number" min="0" max="3"></div>
<div><label>Keyboard channel on this PC (0 = auto)</label><input id="kThis" type="number" min="0" max="3"></div>
<div><label>Mouse channel on other PC (0 = auto)</label><input id="mOther" type="number" min="0" max="3"></div>
<div><label>Keyboard channel on other PC (0 = auto)</label><input id="kOther" type="number" min="0" max="3"></div>
<div><label>Edge switch</label><select id="edge"><option value="1">On — cursor to screen edge switches PC</option><option value="0">Off</option></select></div>
<div><label>Edge push time (ms)</label><input id="dwell" type="number" min="0" max="2000" step="50"></div>
<div><label>Battery low notice at (%)</label><input id="batt" type="number" min="5" max="90"></div>
<div><label>Arrival notification ("Mouse + keyboard are now on this PC")</label>
<select id="notifyArrival"><option value="1">On</option><option value="0">Off</option></select></div>
<div><label>Battery low notification</label>
<select id="notifyBattery"><option value="1">On</option><option value="0">Off</option></select></div>
<div><label>Switch fail notification</label>
<select id="notifySwitchFailed"><option value="1">On</option><option value="0">Off</option></select></div>
</div>
<p><button class="primary" onclick="saveSettings()">Save</button>
<button onclick="switchPC()">Switch to other PC now</button>
<span class="muted">Hotkey backup: Ctrl+Alt+Left / Right</span></p>
</div>

<h2>Buttons &amp; Keys</h2>
<div class="card">
<label>Profile</label>
<select id="profile" onchange="renderControls()"></select>
<input id="newExe" placeholder="app.exe (per-app profile)">
<button onclick="addProfile()">Add profile</button>
<button onclick="delProfile()">Delete profile</button>
<div id="controls"></div>
<p class="muted">Click a control's action to change it. Paste 2nd / 3rd clipboard item can be added to any mouse button or keyboard key.</p>
</div>

<h2>Clipboard (AnsFlow)</h2>
<div class="card">
<p class="muted">Only copies made while AnsFlow runs appear here - old Windows history and Windows-pinned items stay out. Paste 2nd/3rd and the Win+V list paste from here, images included. Hide removes an item from AnsFlow only (Windows keeps it) and it will not come back. Clear all keeps pinned items in both AnsFlow and Windows. Between PCs only the latest copy syncs.</p>
<p><button onclick="clipAction('clear','')">Clear all (keep pinned)</button></p>
<div id="clip"></div>
</div>

<h2>Offline Backup</h2>
<div class="card">
<button onclick="downloadBackup()">Download settings backup</button>
<input type="file" id="restoreFile" accept=".json">
<button onclick="restoreBackup()">Restore from file</button>
<p class="muted">Backup file has no pair code and no clipboard history. Keep it anywhere offline.</p>
</div>

<div id="picker"><div id="pickerBox">
<h3 id="pickerTitle" style="margin:4px 0"></h3>
<input id="pickerSearch" placeholder="Search action…" style="width:94%" oninput="renderPicker()">
<div id="pickerList"></div>
<p><button onclick="closePicker()">Cancel</button></p>
</div></div>

<script>
const token=new URLSearchParams(location.search).get('t');
let S=null, pickControl=null, formFilled=false;
async function api(path,opts){opts=opts||{};opts.headers={'X-AnsFlow-Token':token,'Content-Type':'application/json'};
 const r=await fetch(path,opts); if(!r.ok) throw new Error(await r.text()); return r;}
async function load(){try{const r=await api('/api/state');S=await r.json();render();}catch(e){document.getElementById('status').innerHTML='<span class=bad>Cannot connect to the app - open Settings again from the tray</span>';}}
function esc(s){return String(s??'').replace(/[&<>"]/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]))}
function render(){
 document.getElementById('ver').textContent='v'+S.version;
 const d=S.devices.map(x=>'<div class="row"><div class="name">'+(x.kind=='mouse'?'MX Master 4 (mouse)':'MX Keys (keyboard)')+
  '</div><div class="'+(x.present?'ok':'bad')+'">'+(x.present?('On this PC · channel '+x.channel+' · '+x.receiver):'Not on this PC')+'</div>'+
  '<div>'+(x.battery>=0?('Battery '+x.battery+'%'+(x.charging?' charging':'')):'Battery —')+'</div></div>').join('');
 const peers=(S.peers||[]).length?S.peers.map(p=>'<div class="row"><div class="name">Other PC: '+esc(p.name)+' ('+esc(p.ip)+')</div><div>'+esc(p.side)+'</div></div>').join('')
  :'<div class="row"><div class="name bad">Other PC not found yet — install AnsFlow there and keep both PCs on same Wi-Fi/LAN</div></div>';
 const sideWarn=(S.peers||[]).some(p=>p.side==S.settings.side)?'<p class="bad">⚠ Both PCs are set to '+esc(S.settings.side)+' - set one to Left and one to Right, otherwise edge switching will go the wrong way</p>':'';
 document.getElementById('status').innerHTML=d+peers+sideWarn+(S.paused?'<p class="bad">Switching paused (tray menu)</p>':'');
 const s=S.settings;
 if(formFilled && ['INPUT','SELECT','TEXTAREA'].includes(document.activeElement.tagName)){renderControls();return;}
 formFilled=true;
 pcName.value=s.pcName;side.value=s.side;pairCode.value=s.pairCode||'';
 mThis.value=s.mouseChannelThis;kThis.value=s.keyboardChannelThis;
 mOther.value=s.mouseChannelOther;kOther.value=s.keyboardChannelOther;
 edge.value=s.edgeSwitch?'1':'0';dwell.value=s.edgeDwellMs;batt.value=s.batteryLowPercent;
 notifyArrival.value=s.notifyArrival?'1':'0';notifyBattery.value=s.notifyBattery?'1':'0';notifySwitchFailed.value=s.notifySwitchFailed?'1':'0';
 peerId.innerHTML='<option value="">Auto (only other PC)</option>'+(S.peers||[]).map(p=>
  '<option value="'+esc(p.id)+'"'+(s.peerId==p.id?' selected':'')+'>'+esc(p.name)+' — '+esc(p.ip)+'</option>').join('');
 const profs=Object.keys(s.profiles||{});
 const cur=profile.value;
 profile.innerHTML='<option value="">All apps (global)</option>'+profs.map(p=>'<option value="'+esc(p)+'">'+esc(p)+'</option>').join('');
 if([...profile.options].some(o=>o.value==cur))profile.value=cur;
 renderControls();
 clip.innerHTML=(S.clipboard||[]).length?S.clipboard.map((c,i)=>'<div class="row"><div>'+(i+1)+'</div><div class="name clip">'+(c.pinned?'📌 ':'')+esc(c.preview)+'</div>'+
  '<button onclick="clipAction(\'pin\',\''+c.id+'\')">'+(c.pinned?'Unpin':'Pin')+'</button>'+
  '<button onclick="clipAction(\'hide\',\''+c.id+'\')">Hide</button>'+
  '<button onclick="clipAction(\'delete\',\''+c.id+'\')">Delete</button></div>').join('')
  :'<span class="muted">Copy some text or an image, it will show here.</span>';
}
function actionName(a){if(!a)return'Default';const d=S.actions.find(x=>x.id==a.action);
 let n=d?d.name:a.action; if(a.action=='keyboard-shortcut'&&a.shortcut)n+=' ('+a.shortcut+')';return n;}
function renderControls(){
 const prof=profile.value;
 const map=prof?(S.settings.profiles[prof]||{}):S.settings.assignments;
 let html='',group='';
 for(const c of S.controls){
  if(c.group!=group){group=c.group;html+='<div class="cat">'+group+'</div>';}
  html+='<div class="row"><div class="name">'+esc(c.name)+'</div>'+
   '<button onclick="openPicker(\''+c.id+'\',\''+esc(c.name).replace(/'/g,'')+'\')">'+esc(actionName(map[c.id]))+'</button></div>';
 }
 controls.innerHTML=html;
}
function openPicker(id,name){pickControl=id;pickerTitle.textContent=name;pickerSearch.value='';
 picker.style.display='flex';renderPicker();}
function closePicker(){picker.style.display='none';}
function renderPicker(){
 const q=pickerSearch.value.toLowerCase();let html='',cat='';
 for(const a of S.actions){
  if(q&&!a.name.toLowerCase().includes(q))continue;
  if(a.category!=cat){cat=a.category;html+='<div class="cat">'+cat+'</div>';}
  html+='<button class="act" onclick="pick(\''+a.id+'\')"><span class="dots">⠿</span>'+esc(a.name)+'</button>';
 }
 pickerList.innerHTML=html||'<p class="muted">No action found</p>';
}
async function pick(action){
 let shortcut='';
 if(action=='keyboard-shortcut'){
  shortcut=prompt('Type a shortcut, e.g. ctrl+shift+t or alt+f4');
  if(!shortcut)return;
 }
 await api('/api/assign',{method:'POST',body:JSON.stringify({profile:profile.value,control:pickControl,action,shortcut})});
 closePicker();load();
}
async function saveSettings(){
 await api('/api/settings',{method:'POST',body:JSON.stringify({
  pcName:pcName.value,side:side.value,pairCode:pairCode.value,peerId:peerId.value,
  mouseChannelThis:+mThis.value,keyboardChannelThis:+kThis.value,
  mouseChannelOther:+mOther.value,keyboardChannelOther:+kOther.value,
  edgeSwitch:edge.value=='1',edgeDwellMs:+dwell.value,batteryLowPercent:+batt.value,
  notifyArrival:notifyArrival.value=='1',notifyBattery:notifyBattery.value=='1',notifySwitchFailed:notifySwitchFailed.value=='1'})});
 alert('Saved');load();
}
async function switchPC(){const r=await api('/api/switch',{method:'POST',body:'{}'});
 const j=await r.json(); if(!j.ok)alert('Switch failed - check that the mouse/keyboard are on this PC and the channel numbers are correct. Log: tray menu > Open log');}
async function addProfile(){if(!newExe.value.trim())return;
 await api('/api/profile',{method:'POST',body:JSON.stringify({exe:newExe.value})});newExe.value='';load();}
async function delProfile(){if(!profile.value)return;
 if(!confirm('Delete profile '+profile.value+'?'))return;
 await api('/api/profile',{method:'POST',body:JSON.stringify({exe:profile.value,delete:true})});profile.value='';load();}
function downloadBackup(){location.href='/api/backup?t='+token;}
async function restoreBackup(){const f=restoreFile.files[0];if(!f){alert('Select a file first');return;}
 const text=await f.text();
 await api('/api/restore',{method:'POST',body:text});alert('Settings restored');load();}
async function checkUpdate(){
 updateInfo.textContent='Checking...';installBtn.style.display='none';
 try{const r=await api('/api/update/check',{method:'POST',body:'{}'});const j=await r.json();
  if(!j.ok){updateInfo.innerHTML='<span class=bad>'+esc(j.error)+'</span>';return;}
  if(j.newer){updateInfo.innerHTML='New update available: <b>v'+esc(j.latest)+'</b> (current v'+esc(j.current)+') '+esc(j.notes||'');
   installBtn.style.display='';}
  else updateInfo.textContent='You are on the latest version (v'+j.current+'). No update.';
 }catch(e){updateInfo.innerHTML='<span class=bad>Check failed: '+esc(e.message)+'</span>';}
}
async function installUpdate(){
 if(!confirm('Download the update and run setup? Choose Yes in setup to install; your settings will be kept.'))return;
 updateInfo.textContent='Downloading...';
 const r=await api('/api/update/install',{method:'POST',body:'{}'});const j=await r.json();
 updateInfo.textContent=j.ok?('Setup started (v'+j.version+') - choose Yes in the setup window'):('Install failed: '+j.error);
}
async function clipAction(action,id){
 if(action=='clear'&&!confirm('Clear all clipboard items except pinned, in AnsFlow and Windows?'))return;
 await api('/api/clipboard',{method:'POST',body:JSON.stringify({action,id})});load();
}
load();setInterval(load,5000);
</script></body></html>`
