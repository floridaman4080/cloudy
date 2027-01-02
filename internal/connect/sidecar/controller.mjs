import { readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { createCipheriv, createHash } from "node:crypto";
import { createInterface } from "node:readline";
import { NeteaseRealtimeTransport } from "./nim-runtime/realtimeTransport.js";

const dir=fileURLToPath(new URL(".",import.meta.url));
let mainId="";
const state=new Map(), secrets=new Map(), sensitive=new Set();
let activeState=state, activeSecrets=secrets;
const nativeFetch=globalThis.fetch;
const allowed=new Set([
 "/eapi/login/qrcode/unikey","/eapi/login/qrcode/client/login","/api/nuser/account/get",
 "/eapi/listen/together/status/get","/eapi/listen/together/room/check",
 "/eapi/listen/together/play/invitation/accept","/eapi/listen/together/sync/playlist/get",
 "/eapi/listen/together/heartbeat","/eapi/listen/together/play/command/report",
 "/eapi/listen/together/end/v2","/eapi/listen/together/sync/list/command/report","/eapi/v3/song/detail"
]);
let capturedChatRoom=null, capturedRoom=null, qrMade=false, scanned=false;
let controller, nimAccount, room, recoveringRoom, chatRoom, command, latest, observedAt=0;
let listVersionRoom, listVersion=0;
let nativeListMode="", nativeFMOwner="";
let seq=0, beatAt=0, interval, lastLine="", pending=Promise.resolve(), running=true, polling=false, retryAt=0, serverOffset=null;
const echoes=new Map();
const out=(label,value={})=>console.log("PROBE "+label+" "+JSON.stringify(value));
function safeError(err){
 let message=String(err?.message??"跨设备操作失败");
 for(const item of sensitive){if(typeof item==="string"&&item.length>4)message=message.split(item).join("[credential]")}
 message=message.replace(/[A-Za-z0-9_+\/=-]{45,}/g,"[redacted]");
 return {type:err?.name??"Error",serviceCode:err?.serviceCode,message:message.slice(0,220)};
}
function actor(id){
 if(id===null||id===undefined)return "unknown";
 id=String(id);
 return id===mainId?"phone-main":id===controller||id===nimAccount?"controller":"unknown";
}
const transport=new NeteaseRealtimeTransport(true,undefined,event=>{
 if(event.serverSeq && Math.abs(event.receivedAtMs-event.serverSeq)<120000)serverOffset=event.receivedAtMs-event.serverSeq;
 const sender=actor(event.senderId);
 if(sender==="controller"&&echoes.has(event.clientSeq)) echoes.get(event.clientSeq)(event);
 if(room&&sender!=="unknown"&&event.songId&&["PLAY","PAUSE"].includes(event.playStatus)&&event.serverSeq>0&&(!command||event.serverSeq>command.serverSeq)){
  command={user:event.senderId,type:event.commandType,song:event.songId,former:event.formerSongId,playing:event.playStatus==="PLAY",
   progress:event.progressMs,clientSeq:event.clientSeq,serverSeq:event.serverSeq};
  observedAt=event.receivedAtMs;
 }
 out("NIM_EVENT",{actor:sender,type:event.commandType,song:event.songId,former:event.formerSongId,
 playing:event.playStatus,progress:event.progressMs,clientSeq:event.clientSeq,serverSeq:event.serverSeq,
 receivedAt:event.receivedAtMs});
});
async function playbackSnapshot(){
 if(!room)throw new Error("手机房间未连接");
 const result=await together.sync({room});
 latest=result;
 if(result.command && (!command || result.command.serverSeq >= command.serverSeq)){
   if(!command||result.command.serverSeq!==command.serverSeq)observedAt=Date.now();
   command=result.command;
   if(actor(command.user)==="controller")seq=Math.max(seq,command.clientSeq||0);
 }
 return {...result,command};
}
globalThis.fetch=async(url,options)=>{
 const target=new URL(url);
 if(!["music.163.com","interfacepc.music.163.com"].includes(target.hostname)||!allowed.has(target.pathname))
  throw new Error("Unexpected request path blocked");
 const timeout=AbortSignal.timeout(15000);
 const signal=options?.signal?AbortSignal.any([options.signal,timeout]):timeout;
 const response=await nativeFetch(url,{...options,signal});
 if(target.pathname==="/eapi/listen/together/status/get"||target.pathname==="/eapi/listen/together/play/invitation/accept"){
  const payload=await response.clone().json().catch(()=>null);
  const data=payload?.data, info=data?.roomInfo??payload?.roomInfo;
  const foundRoom=info?.roomId??data?.roomId;
  const foundChat=info?.chatRoomId??data?.chatRoomId;
  if(foundRoom&&foundChat){capturedRoom=String(foundRoom);capturedChatRoom=String(foundChat);}
 }
 if(target.pathname==="/eapi/listen/together/sync/playlist/get"){
  const payload=await response.clone().json().catch(()=>null);
  const list=payload?.data?.playlist;
  if(list){
   nativeListMode=String(list.listMode??"");
   let params=list.listModeParam;
   if(typeof params==="string")try{params=JSON.parse(params)}catch{params=null}
   nativeFMOwner=String(params?.fmRcmdUid??"");
  }
 }
 return response;
};
globalThis.host={
 storage:{get:key=>structuredClone(activeState.get(key)),set:(key,value)=>activeState.set(key,structuredClone(value)),remove:key=>activeState.delete(key)},
 secrets:{get:key=>activeSecrets.get(key),set:(key,value)=>activeSecrets.set(key,value),remove:key=>activeSecrets.delete(key)},
 setting:()=>"",language:()=>"en",t:text=>text,
 crypto:{
  md5:text=>createHash("md5").update(text).digest("hex"),
  aesEcbEncrypt:(key,text)=>{const cipher=createCipheriv("aes-128-ecb",Buffer.from(key),null);return Buffer.concat([cipher.update(text),cipher.final()]).toString("hex");}
 },
 signInPrompt:prompt=>{
  if(prompt.qr&&!qrMade){
   qrMade=true;out("QR",{url:prompt.qr});
  }else if(prompt.qr&&!scanned){scanned=true;out("SCANNED")}
 }
};
const source=readFileSync(join(dir,"index.js"),"utf8");
const plugin=await import("data:text/javascript;base64,"+Buffer.from(source).toString("base64"));
const together=plugin.cloudy.together;
let primaryPlugin;
// The independent hub obtains this cookie from the company computer's keyring.
// Main-account API work shares the serialized command loop, but uses an
// isolated plugin instance and never alters the small account's state.
async function withPrimary(session,run){
 if(typeof session!=="string"||!session)throw new Error("公司电脑的主账号尚未登录");
 sensitive.add(session);
 try{
  for(const value of Object.values(JSON.parse(session)))if(typeof value==="string")sensitive.add(value);
  if(!primaryPlugin){
   const adapter=readFileSync(join(dir,"netease_native_fm.js"),"utf8");
   primaryPlugin=await import("data:text/javascript;base64,"+Buffer.from(source+"\n"+adapter).toString("base64"));
  }
  activeState=new Map();activeSecrets=new Map([["cookies",session]]);
  const account=await primaryPlugin.account();
  if(String(account?.id)!==mainId)throw new Error("公司电脑的主账号已变化");
  return await run(primaryPlugin);
 }finally{activeState=state;activeSecrets=secrets}
}
async function getNimCredentials(){
 const cookies=JSON.parse(secrets.get("cookies")||"{}");
 for(const value of Object.values(cookies))if(typeof value==="string")sensitive.add(value);
 if(!cookies.MUSIC_U)throw new Error("Authenticated controller session missing");
 const excluded=new Set(["os","osver","appver","channel","versioncode","buildver","resolution","requestid"]);
 const now=Date.now();
 const cookie=Object.entries(cookies).filter(([key])=>!excluded.has(key.toLowerCase())).map(([key,value])=>key+"="+value).concat([
  "osver=15.5","os=osx","appver=3.1.10.5100","channel=netease","versioncode=140",
  "buildver="+Math.floor(now/1000),"resolution=1920x1080","requestId="+now+"_"+String(Math.floor(Math.random()*1000)).padStart(4,"0")
 ]).join("; ");
 const response=await nativeFetch("https://interface3.music.163.com/api/middle/im/token/get?bizName=music_listenTogether",{
  method:"GET",
  headers:{cookie,accept:"application/json","accept-language":"zh-CN,zh;q=0.9",
  "user-agent":"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"},
  signal:AbortSignal.timeout(15000),redirect:"error"
 });
 const payload=await response.json().catch(()=>null);
 out("NIM_TOKEN_RESPONSE",{http:response.status,code:payload?.code,accountPresent:!!payload?.data?.accId,tokenPresent:!!payload?.data?.token,addressCount:payload?.data?.addr?.length??0});
 if(!response.ok||Number(payload?.code)!==200||!payload?.data?.accId||!payload?.data?.token)throw new Error("NIM token request failed; HTTP "+response.status+", service "+(payload?.code??"unknown"));
 const token=String(payload.data.token);
 sensitive.add(token);
 nimAccount=String(payload.data.accId);
 const addresses=Array.isArray(payload.data.addr)?payload.data.addr.filter(x=>typeof x==="string"):[];
 return {accId:nimAccount,token,addresses};
}
function nimSummary(){
 const s=transport.getStatus();
 return {connected:s.connected,credentialsReady:s.credentialsReady,chatRoomPresent:!!s.chatRoomId,lastError:s.lastError?safeError(new Error(s.lastError)).message:null};
}
async function connectNim(){
 if(!room)throw new Error("手机房间未连接");
 const http=await together.status({});
 if(http.room?.id!==room)throw new Error("手机房间已结束");
 if(capturedRoom!==room||!capturedChatRoom)throw new Error("手机房间暂未提供实时连接");
 chatRoom=capturedChatRoom;
 const credentials=await getNimCredentials();
 out("NIM_CONNECTING",{chatRoomPresent:true});
 try{await transport.connect({roomId:room,chatRoomId:chatRoom,credentials});}
 finally{out("NIM_STATUS",nimSummary())}
}
async function retryNim(){
 retryAt=Date.now()+15000;
 try{await connectNim()}catch(err){lastLine="";out("POLL_ERROR",safeError(err))}
}
function roomSummary(s){
 const users=s.room?.users??[];
 return {status:s.status,roomId:s.room?.id??"",roomPresent:!!s.room?.id,memberCount:users.length,mainPresent:users.some(u=>String(u.id)===mainId),controllerPresent:users.some(u=>String(u.id)===controller)};
}
function summarize(value){
 const c=value.command;
 // On a cold start, the latest command can be minutes old. Its server
 // sequence is the command time, just as in ordinary Together. Use the
 // local clock until a realtime event or heartbeat measures the offset.
 const commandAge=observedAt-(c?.serverSeq??0);
 const anchor=serverOffset!==null && c?.serverSeq>0 ? Math.min(observedAt,c.serverSeq+serverOffset) :
  c?.playing&&commandAge>=0&&commandAge<600000 ? c.serverSeq : observedAt;
 const controllerVersion=ownListVersion(value.list?.versions);
 return {command:c?{song:c.song,former:c.former,playing:c.playing,progress:c.progress,type:c.type,actor:actor(c.user),clientSeq:c.clientSeq,serverSeq:c.serverSeq,observedAt:anchor}:null,queue:value.list?.display??[],random:value.list?.random??[],mode:value.list?.mode??"",listMode:nativeListMode,fmOwner:actor(nativeFMOwner),controllerVersion,controllerVersionPending:listVersionRoom===room&&controllerVersion<listVersion};
}
async function detachRoom(recover=false){
 recoveringRoom=recover?room:undefined;
 room=undefined;command=undefined;latest=undefined;chatRoom=undefined;
 seq=0;beatAt=0;observedAt=0;lastLine="";serverOffset=null;
 capturedRoom=null;capturedChatRoom=null;
 nativeListMode="";nativeFMOwner="";
 try{await transport.disconnect()}finally{out("ROOM_ENDED",{recovering:!!recoveringRoom})}
}
async function observe(heartbeat=true){
 if(!room)throw new Error("手机房间未连接");
 const status=await together.status({});
 if(!status.room||status.room.id!==room){
  await detachRoom(true);return;
 }
 const result=await playbackSnapshot();
 if(heartbeat&&!transport.getStatus().connected&&Date.now()>=retryAt){
  await retryNim();
 }
 const heartbeating=heartbeat&&command&&Date.now()>=beatAt;
 if(heartbeating){
  const position=currentProgress();
  const beat=await together.heartbeat({room,song:command.song,playing:command.playing,progress:position});
  if(beat.server>0&&Math.abs(Date.now()-beat.server)<120000)serverOffset=Date.now()-beat.server;
  beatAt=Date.now()+Math.max(3000,Math.min(15000,beat.next||5000));
 }
 const summary={...roomSummary(status),...summarize(result),nimConnected:transport.getStatus().connected};
 const line=JSON.stringify(summary);
 if(line!==lastLine||heartbeating){lastLine=line;out("HTTP_OBSERVED",summary)}
 return summary;
}
function currentProgress(){
 if(!command)return 0;
 if(!command.playing)return Math.max(0,command.progress||0);
 const anchor=summarize({command}).command.observedAt;
 const elapsed=Math.max(0,Date.now()-anchor);
 return Math.max(0,Math.round((command.progress||0)+elapsed));
}
async function sendReport(report){
 if(!transport.getStatus().connected)throw new Error("实时连接暂不可用");
 report.seq=Math.max(seq+1,Date.now());
 seq=report.seq;
 let timer;
 const confirmed=new Promise((resolve,reject)=>{
  echoes.set(report.seq,resolve);
  timer=setTimeout(()=>reject(new Error("手机播放指令确认超时")),8000);
 });
 // Attach a rejection handler even while the request itself is pending.
 confirmed.catch(()=>{});
 try {
  await together.send({room,report});
  const beat=await together.heartbeat({room,song:report.song,playing:report.playing,progress:report.progress});
  beatAt=Date.now()+Math.max(3000,Math.min(15000,beat.next||5000));
  const event=await confirmed;
  const result={type:report.type,song:report.song,former:report.former,playing:report.playing,progress:report.progress,
   actor:"controller",clientSeq:report.seq,serverSeq:event.serverSeq,observedAt:event.receivedAtMs};
  if(!command||result.serverSeq>=command.serverSeq){
   command={...result,user:controller};observedAt=event.receivedAtMs;
  }
  return result;
 } finally {clearTimeout(timer);echoes.delete(report.seq)}
}
async function cleanup(endRoom=false){
 running=false;clearInterval(interval);
 if(room&&endRoom){
  try{await together.end({room});out("TEST_ROOM_ENDED")}catch(err){out("END_ERROR",safeError(err))}
 }
 room=undefined;
 try{await transport.shutdown()}catch(err){out("NIM_SHUTDOWN_ERROR",safeError(err))}
 secrets.clear();state.clear();sensitive.clear();
}
async function normalizeInvite(text){
 let url=new URL(String(text).match(/https:\/\/[^\s<>，。]+/)?.[0]??"");
 for(let i=0;i<4&&url.hostname==="163cn.tv";i++){
  if(url.protocol!=="https:"||!/^\/[\w-]+\/?$/.test(url.pathname)||url.username||url.password||url.port)throw new Error("一起听邀请链接无效");
  const response=await nativeFetch(url,{redirect:"manual",signal:AbortSignal.timeout(10000)});
  const location=response.headers.get("location");
  if(!location)throw new Error("一起听邀请链接已过期");
  url=new URL(location,url);
 }
 if(url.protocol!=="https:"||url.hostname!=="st.music.163.com"||url.username||url.password||url.port||!/^\/listen-together\/share\/(?:index\.html)?$/.test(url.pathname))throw new Error("一起听邀请链接无效");
 url.pathname="/listen-together/share/";
 return url.href;
}
async function attachRoom(id){
 room=id;recoveringRoom=undefined;beatAt=0;retryAt=0;lastLine="";
 const status=await observe(false);
 if(!status)throw new Error("手机房间已结束");
 out("JOIN_RESULT",status);
 await retryNim();
 if(transport.getStatus().connected)await observe(false);
}
async function recoverRoom(){
 const status=await together.status({});
 if(status.room?.id===recoveringRoom&&status.room.users?.some(u=>String(u.id)===mainId)){
  await attachRoom(recoveringRoom);
 }
}
async function login(input){
 if(controller)throw new Error("小号已经登录");
 mainId=String(input.mainId??"");
 if(!/^\d+$/.test(mainId))throw new Error("请先登录网易云主账号");
 qrMade=false;scanned=false;
 let account=null;
 if(input.session){
  secrets.set("cookies",input.session);
  try{account=await plugin.account()}catch(err){secrets.clear();if(input.restoreOnly)throw err}
 }
 if(!account&&input.restoreOnly)throw new Error("小号登录已失效，请重新连接小号");
 if(!account)account=await plugin.signIn();
 const id=String(account?.id??"");
 if(!/^\d+$/.test(id)||id===mainId){secrets.clear();state.clear();throw new Error("请使用不同于主账号的小号")}
 controller=id;
 out("CONTROLLER_SIGNED_IN",{name:account.name??"",controller:id,session:secrets.get("cookies")??""});
 const status=await together.status({});
 const summary=roomSummary(status);
 if(summary.roomPresent&&summary.mainPresent&&summary.controllerPresent&&(!input.expectedRoom||summary.roomId===input.expectedRoom)){
  await attachRoom(summary.roomId);
 }else{
  out("ROOM_NOT_FOUND");
 }
}
function checkedQueue(input){
 const queue=input.queue;
 if(!Array.isArray(queue)||!queue.length||queue.length>500||new Set(queue).size!==queue.length||queue.some(id=>!/^\d+$/.test(id))||!queue.includes(input.song))throw new Error("当前队列无法同步");
 return queue;
}
function queueMatches(input,queue){
 const mode=["ORDER_LOOP","SINGLE_LOOP","RANDOM"].includes(input.mode)?input.mode:"ORDER_LOOP";
 return (!input.clearFM||nativeListMode!=="FM")&&JSON.stringify(queue)===JSON.stringify(latest?.list?.display)&&mode===latest?.list?.mode&&
  (mode!=="RANDOM"||JSON.stringify(input.random)===JSON.stringify(latest?.list?.random));
}
async function awaitNativeFM(song){
 for(let i=0;i<5;i++){
  await observe(false);
  if(!room||!command)throw new Error("暂未取得手机播放状态");
  if(nativeListMode==="FM"&&actor(nativeFMOwner)==="phone-main"&&latest?.list?.display?.includes(song))return;
  if(i<4)await new Promise(resolve=>setTimeout(resolve,450));
 }
 throw new Error("主账号私人漫游房间尚未确认");
}
function ownListVersion(versions){
 return Math.max(0,...(versions??[]).filter(v=>String(v.user)===controller).map(v=>Number(v.version)||0));
}
async function replaceQueue(input,queue,repairVersion=false){
 const mode=["ORDER_LOOP","SINGLE_LOOP","RANDOM"].includes(input.mode)?input.mode:"ORDER_LOOP";
 const versions=latest?.list?.versions??[];
 const ownVersion=ownListVersion(versions);
 // A hub request based on an old ordinary-list snapshot must not replace a
 // newly activated native room. Identical queues need no controller repair.
 if(input.expectedRoom&&nativeListMode==="FM"&&!input.clearFM){
  if(!queueMatches(input,queue))throw new Error("手机已进入私人漫游，请同步后重试选歌");
  return ownVersion;
 }
 const versionCurrent=ownVersion>0&&(listVersionRoom!==room||ownVersion>=listVersion);
 if(queueMatches(input,queue)&&(!repairVersion||versionCurrent))return ownVersion;
 // As in ordinary Together, every replacement advances the sender's
 // version and preserves the other member's. Without it the phone can
 // retain its cached playlist even when the service has accepted new songs.
 if(listVersionRoom!==room){
  listVersionRoom=room;
  listVersion=0;
 }
 listVersion=Math.max(listVersion,ownVersion)+1;
 const nextVersions=[...versions.filter(v=>String(v.user)!==controller),{user:controller,version:listVersion}];
 await together.replace({room,list:{display:queue,random:input.random,mode,versions:nextVersions}});
 return listVersion;
}
async function syncQueue(input){
 const queue=checkedQueue(input);
 if(input.primarySession)await preparePrimaryFM(input);
 if(input.nativeFM){
  await awaitNativeFM(input.song);
  out("QUEUE_SYNCED",{id:input.id,applied:true});
  return;
 }
 await observe(false);
 verifyExpected(input);
 if(!room||!command)throw new Error("暂未取得手机播放状态");
 // A radio refill supplies choices; it must not overwrite a song the
 // phone has just selected outside that list or send play/seek commands.
 let version=0;
 if(queue.includes(command.song)){
  version=await replaceQueue(input,queue,input.repairVersion===true);
  await observe(false);
 }
 out("QUEUE_SYNCED",{id:input.id,applied:queueMatches(input,queue)&&ownListVersion(latest?.list?.versions)>=version});
}
async function alignTransferPlayback(input){
 const sameSong=command.song===input.song, formerProgress=currentProgress();
 if(!sameSong)await sendReport({type:"GOTO",song:input.song,former:command.song,playing:input.playing,progress:0});
 const elapsed=input.playing&&Number.isFinite(input.observedAt)?Math.max(0,Date.now()-input.observedAt):0;
 const progress=Math.round(Math.min(input.progress+elapsed,input.duration>0?input.duration:Infinity));
 let result=await sendReport({type:input.playing?"PLAY":"PAUSE",song:input.song,former:input.song,playing:input.playing,progress});
 if(input.playing&&(progress>1000||(sameSong&&input.observedAt&&Math.abs(formerProgress-progress)>1000))){
  result=await sendReport({type:"PROGRESS",song:input.song,former:input.song,playing:true,progress});
 }
 return result;
}
// Replacing a native FM list can trigger a second server-generated batch and
// a controller playback command after the first PLAY has been accepted.
// Finish the transfer only once the selected song survives initialization.
async function settleNativeFM(input,result){
 let until=Date.now()+3000, corrections=0;
 while(Date.now()<until){
  await new Promise(resolve=>setTimeout(resolve,350));
  await observe(false);
  if(!room||!command)throw new Error("手机私人漫游房间暂不可用");
  if(command.serverSeq<result.serverSeq)continue;
  if(actor(command.user)==="phone-main")return result;
  // NetEase can initialize another recommendation batch with a new PLAY
  // command for the very same song at zero. A newer controller event during
  // this serialized initialization is not a user seek. Restore the running
  // playback anchor just as we do if initialization jumps to another song.
  const expectedProgress=result.progress+(result.playing?Math.max(0,Date.now()-result.observedAt):0);
  const resetSameSong=command.song===input.song&&command.serverSeq>result.serverSeq&&
   input.playing&&command.playing&&expectedProgress-currentProgress()>1400;
  if(command.song===input.song&&!resetSameSong)continue;
  if(nativeListMode!=="FM"||actor(nativeFMOwner)!=="phone-main"||
     !latest?.list?.display?.includes(input.song)||corrections>=2)
   throw new Error("私人漫游初始化后，所选歌曲暂无法同步");
  corrections++;
  // When it is already the selected playing song, only repair its position;
  // sending another PLAY would itself risk restarting the decoder.
  if(resetSameSong){
   const progress=Math.round(Math.min(expectedProgress,input.duration>0?input.duration:Infinity));
   result=await sendReport({type:"PROGRESS",song:input.song,former:input.song,playing:true,progress});
  }else result=await alignTransferPlayback(input);
  until=Date.now()+3000;
 }
 return result;
}
async function transfer(input){
 if(input.nativeFM&&input.nativeInit&&!Number.isFinite(input.observedAt))input.observedAt=Date.now();
 if(input.primarySession)await preparePrimaryFM(input);
 if(input.nativeFM)await awaitNativeFM(input.song);
 else await observe(false);
 if(!input.primarySession)verifyExpected(input);
 if(!room||!command)throw new Error("暂未取得手机播放状态");
 const queue=checkedQueue(input);
 if(!input.nativeFM)await replaceQueue(input,queue);
 let result=await alignTransferPlayback(input);
 if(input.nativeFM&&input.nativeInit)result=await settleNativeFM(input,result);
 out("TRANSFERRED",{id:input.id,...result});
}
function verifyExpected(input){
 if(input.expectedRoom&&(room!==input.expectedRoom||!command||command.serverSeq!==input.expectedSeq))
  throw new Error("其他设备已经改变播放状态，请重试");
}
async function preparePrimaryFM(input){
 await observe(false);
 verifyExpected(input);
 const queue=checkedQueue(input), versions=latest?.list?.versions??[];
 const own=Math.max(0,...versions.filter(v=>String(v.user)===mainId).map(v=>Number(v.version)||0));
 const list={display:queue,random:queue,mode:"ORDER_LOOP",versions:[...versions.filter(v=>String(v.user)!==mainId),{user:mainId,version:own+1}]};
 await withPrimary(input.primarySession,async p=>{
  const status=await p.cloudy.together.status({});
  if(status.room?.id!==room)throw new Error("主账号已不在当前房间");
  await p.replaceNativeFMRoom({user:mainId,room,list});
 });
}
async function joinInvitation(inv){
 if(!controller)throw new Error("请先绑定小号");
 if(String(inv.inviter)!==mainId)throw new Error("邀请必须来自已登录的手机主账号");
 if(typeof inv.room!=="string"||!(/^[\w-]+$/).test(inv.room))throw new Error("手机房间无效");
 if(room){
  if(room!==inv.room)throw new Error("已连接一个手机房间");
  const snapshot=await observe(false);
  if(snapshot)out("JOIN_RESULT",snapshot);
  return;
 }
 const s=await together.status({});
 if(s.room&&s.room.id!==inv.room)throw new Error("请先让小号退出另一个一起听房间");
 if(!s.room){
  const check=await together.check({room:inv.room});
  out("ROOM_CHECK",{joinable:check.joinable,type:check.type,status:check.status});
  if(!check.joinable)throw new Error("无法加入房间，请确认手机仍在等待加入");
  const joined=await together.accept({room:inv.room,inviter:mainId});
  if(joined.id&&joined.id!==inv.room)throw new Error("邀请与手机房间不一致");
 }
 const confirmed=roomSummary(await together.status({}));
 if(confirmed.roomId!==inv.room||confirmed.memberCount!==2||!confirmed.mainPresent||!confirmed.controllerPresent)
  throw new Error("未确认主账号与小号进入同一房间");
 await attachRoom(inv.room);
}
async function handle(input){
 switch(input.action){
  case "login":await login(input);break;
  case "join":{
   const inv=await together.parse({text:await normalizeInvite(input.link)});
   await joinInvitation(inv);
   break;
  }
  case "join-room":await joinInvitation({room:input.room,inviter:input.inviter});break;
  case "hub-discover":{
   if(!room){
    const found=await withPrimary(input.primarySession,p=>p.cloudy.together.status({}));
    const candidate=found.room;
    if(candidate?.id&&String(candidate.creator)===mainId&&
     (candidate.users?.length===1&&String(candidate.users[0].id)===mainId||
      candidate.users?.length===2&&candidate.users.some(u=>String(u.id)===mainId)&&candidate.users.some(u=>String(u.id)===controller)))
     await joinInvitation({room:candidate.id,inviter:mainId});
   }
   out("HUB_DISCOVERED",{id:input.id});break;
  }
  case "connect":await connectNim();break;
  case "cancel-recovery":recoveringRoom=undefined;break;
  case "transfer":await transfer(input);break;
  case "queue":await syncQueue(input);break;
  case "leave":if(room)await together.end({room});await detachRoom();break;
  case "snapshot":out("SNAPSHOT",{http:await observe(),nim:nimSummary()});break;
  case "play":
  case "pause":{
   await observe(false);
   verifyExpected(input);
   if(!room||!command)throw new Error("暂未取得手机播放状态");
   if(input.song && input.song!==command.song)throw new Error("手机曲目已变化，请重试切换");
   const playing=input.action==="play";
   out("CONFIRMED",{id:input.id,...await sendReport({type:playing?"PLAY":"PAUSE",song:command.song,former:command.song,playing,progress:currentProgress()})});
   break;
  }
  case "seek":{
   await observe(false);
   verifyExpected(input);
   if(!room||!command||!Number.isInteger(input.ms)||input.ms<0)throw new Error("无法调整手机播放进度");
   out("CONFIRMED",{id:input.id,...await sendReport({type:"PROGRESS",song:command.song,former:command.song,playing:command.playing,progress:input.ms})});
   break;
  }
  case "goto":{
   await observe(false);
   verifyExpected(input);
   if(!room||!command)throw new Error("暂未取得手机播放状态");
   const target=input.song||latest?.list?.display?.find(id=>id!==command.song);
   if(!target||!latest?.list?.display?.includes(target))throw new Error("手机队列中没有这首歌");
   out("CONFIRMED",{id:input.id,...await sendReport({type:"GOTO",song:target,former:command.song,playing:true,progress:0})});
   break;
  }
  case "stop":await cleanup(input.end===true);out("STOPPED");process.exit(0);break;
  default:throw new Error("Unknown action");
 }
}
try{
 const rl=createInterface({input:process.stdin,terminal:false});
 rl.on("line",line=>{
  if(!line.trim()||!running)return;
  pending=pending.then(async()=>{
   let input;
   try{input=JSON.parse(line);await handle(input)}
   catch(err){out("ACTION_ERROR",{id:input?.id,...safeError(err)})}
  });
 });
 rl.on("close",()=>{running=false;void pending.then(()=>cleanup(false)).finally(()=>process.exit(0))});
 interval=setInterval(()=>{
  if(!running||(!room&&!recoveringRoom)||polling)return;
  polling=true;
  pending=pending.then(async()=>{
   try{if(running&&room)await observe();else if(running&&recoveringRoom)await recoverRoom()}catch(err){lastLine="";out("POLL_ERROR",safeError(err))}
   finally{polling=false}
  });
 },2500);
}catch(err){
 out("PROBE_ERROR",safeError(err));await cleanup();process.exitCode=1;
}
