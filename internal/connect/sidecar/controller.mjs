import { readFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { createCipheriv, createHash } from "node:crypto";
import { createInterface } from "node:readline";
import { NeteaseRealtimeTransport } from "./nim-runtime/realtimeTransport.js";

const dir=fileURLToPath(new URL(".",import.meta.url));
let mainId="";
const state=new Map(), secrets=new Map(), sensitive=[];
const nativeFetch=globalThis.fetch;
const allowed=new Set([
 "/eapi/login/qrcode/unikey","/eapi/login/qrcode/client/login","/api/nuser/account/get",
 "/eapi/listen/together/status/get","/eapi/listen/together/room/check",
 "/eapi/listen/together/play/invitation/accept","/eapi/listen/together/sync/playlist/get",
 "/eapi/listen/together/heartbeat","/eapi/listen/together/play/command/report",
 "/eapi/listen/together/end/v2","/eapi/listen/together/sync/list/command/report","/eapi/v3/song/detail"
]);
let capturedChatRoom=null, capturedRoom=null, qrMade=false, scanned=false;
let controller, nimAccount, room, chatRoom, command, latest, observedAt=0;
let seq=0, beatAt=0, busy=false, interval, lastLine="", pending=Promise.resolve(), running=true, retryAt=0, serverOffset=null;
const echoes=new Map();
const out=(label,value={})=>console.log("PROBE "+label+" "+JSON.stringify(value));
function safeError(err){
 let message=String(err?.message??"Unknown error");
 for(const item of sensitive){if(typeof item==="string"&&item.length>4)message=message.split(item).join("[credential]")}
 message=message.replace(/[A-Za-z0-9_+\/=-]{45,}/g,"[redacted]");
 return {type:err?.name??"Error",serviceCode:err?.serviceCode,message:message.slice(0,220)};
}
function actor(id){return id===mainId?"phone-main":id===controller||id===nimAccount?"controller":"unknown";}
const transport=new NeteaseRealtimeTransport(true,undefined,event=>{
 if(event.serverSeq)serverOffset=event.receivedAtMs-event.serverSeq;
 if(actor(event.senderId)==="controller"&&echoes.has(event.clientSeq)) echoes.get(event.clientSeq)(event);
 out("NIM_EVENT",{actor:actor(event.senderId),type:event.commandType,song:event.songId,
 playing:event.playStatus,progress:event.progressMs,clientSeq:event.clientSeq,serverSeq:event.serverSeq,
 receivedAt:event.receivedAtMs});
});
async function playbackSnapshot(){
 if(!room)throw new Error("No active test room");
 const result=await together.sync({room});
 latest=result;
 if(result.command){
   if(!command||result.command.serverSeq!==command.serverSeq)observedAt=Date.now();
   command=result.command;
   if(command.user===controller)seq=Math.max(seq,command.clientSeq||0);
 }
 return result;
}
globalThis.fetch=async(url,options)=>{
 const target=new URL(url);
 if(!["music.163.com","interfacepc.music.163.com"].includes(target.hostname)||!allowed.has(target.pathname))
  throw new Error("Unexpected request path blocked");
 const response=await nativeFetch(url,options);
 if(target.pathname==="/eapi/listen/together/status/get"||target.pathname==="/eapi/listen/together/play/invitation/accept"){
  const payload=await response.clone().json().catch(()=>null);
  const data=payload?.data, info=data?.roomInfo??payload?.roomInfo;
  const foundRoom=info?.roomId??data?.roomId;
  const foundChat=info?.chatRoomId??data?.chatRoomId;
  if(foundRoom&&foundChat){capturedRoom=String(foundRoom);capturedChatRoom=String(foundChat);}
 }
 return response;
};
globalThis.host={
 storage:{get:key=>structuredClone(state.get(key)),set:(key,value)=>state.set(key,structuredClone(value)),remove:key=>state.delete(key)},
 secrets:{get:key=>secrets.get(key),set:(key,value)=>secrets.set(key,value),remove:key=>secrets.delete(key)},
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
async function getNimCredentials(){
 const cookies=JSON.parse(secrets.get("cookies")||"{}");
 for(const value of Object.values(cookies))if(typeof value==="string")sensitive.push(value);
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
 sensitive.push(token);
 nimAccount=String(payload.data.accId);
 const addresses=Array.isArray(payload.data.addr)?payload.data.addr.filter(x=>typeof x==="string"):[];
 return {accId:nimAccount,token,addresses};
}
function nimSummary(){
 const s=transport.getStatus();
 return {connected:s.connected,credentialsReady:s.credentialsReady,chatRoomPresent:!!s.chatRoomId,lastError:s.lastError?safeError(new Error(s.lastError)).message:null};
}
async function connectNim(){
 if(!room)throw new Error("No active test room");
 const http=await together.status({});
 if(http.room?.id!==room)throw new Error("HTTP room no longer active");
 if(capturedRoom!==room||!capturedChatRoom)throw new Error("NetEase room did not return a NIM chatRoomId");
 chatRoom=capturedChatRoom;
 const credentials=await getNimCredentials();
 out("NIM_CONNECTING",{chatRoomPresent:true});
 try{await transport.connect({roomId:room,chatRoomId:chatRoom,credentials});}
 finally{out("NIM_STATUS",nimSummary())}
}
function roomSummary(s){
 const users=s.room?.users??[];
 return {status:s.status,roomPresent:!!s.room?.id,memberCount:users.length,mainPresent:users.some(u=>u.id===mainId),controllerPresent:users.some(u=>u.id===controller)};
}
function summarize(value){
 const c=value.command;
 return {command:c?{song:c.song,playing:c.playing,progress:c.progress,type:c.type,actor:actor(c.user),clientSeq:c.clientSeq,serverSeq:c.serverSeq,observedAt:serverOffset===null?Math.min(observedAt,c.serverSeq||observedAt):Math.min(Date.now(),c.serverSeq+serverOffset)}:null,queue:value.list?.display??[],random:value.list?.random??[],mode:value.list?.mode??"",queueCount:value.list?.display?.length??null};
}
async function observe(heartbeat=true){
 if(!room)throw new Error("No active test room");
 const status=await together.status({});
 if(!status.room||status.room.id!==room){
  room=undefined;await transport.disconnect();out("ROOM_ENDED",roomSummary(status));return;
 }
 const result=await playbackSnapshot();
 if(heartbeat&&!transport.getStatus().connected&&Date.now()>=retryAt){
  retryAt=Date.now()+15000;
  try{await connectNim()}catch(err){out("POLL_ERROR",safeError(err))}
 }
 if(heartbeat&&command&&Date.now()>=beatAt){
  const position=currentProgress();
  const beat=await together.heartbeat({room,song:command.song,playing:command.playing,progress:position});
  if(beat.server>0&&Math.abs(Date.now()-beat.server)<120000)serverOffset=Date.now()-beat.server;
  beatAt=Date.now()+Math.max(3000,Math.min(15000,beat.next||5000));
 }
 const summary={...roomSummary(status),...summarize(result),nimConnected:transport.getStatus().connected};
 const line=JSON.stringify(summary);
 if(line!==lastLine){lastLine=line;out("HTTP_OBSERVED",summary)}
 return summary;
}
function currentProgress(){
 if(!command)return 0;
 if(!command.playing)return Math.max(0,command.progress||0);
 const anchor=serverOffset===null?Math.min(observedAt,Number(command.serverSeq)||observedAt):Number(command.serverSeq)+serverOffset;
 const elapsed=Math.max(0,Date.now()-anchor);
 return Math.max(0,Math.round((command.progress||0)+elapsed));
}
async function sendReport(report){
 if(!transport.getStatus().connected)throw new Error("NIM not connected; cannot perform this controlled comparison");
 report.seq=Math.max(seq+1,Date.now());
 seq=report.seq;
 const sentAt=Date.now();
 let timer;
 const confirmed=new Promise((resolve,reject)=>{
  echoes.set(report.seq,resolve);
  timer=setTimeout(()=>reject(new Error("NIM did not confirm playback command")),8000);
 });
 // Attach a rejection handler even while the request itself is pending.
 confirmed.catch(()=>{});
 try {
  await together.send({room,report});
  const beat=await together.heartbeat({room,song:report.song,playing:report.playing,progress:report.progress});
  beatAt=Date.now()+Math.max(3000,Math.min(15000,beat.next||5000));
  await confirmed;
  out("CONFIRMED",{type:report.type,song:report.song,playing:report.playing,progress:report.progress,clientSeq:report.seq,sentAt});
 } finally {clearTimeout(timer);echoes.delete(report.seq)}
}
async function cleanup(endRoom=false){
 running=false;clearInterval(interval);
 if(room&&endRoom){
  try{await together.end({room});out("TEST_ROOM_ENDED")}catch(err){out("END_ERROR",safeError(err))}
 }
 room=undefined;
 try{await transport.shutdown()}catch(err){out("NIM_SHUTDOWN_ERROR",safeError(err))}
 secrets.clear();state.clear();sensitive.length=0;
}
async function normalizeInvite(text){
 let url=new URL(String(text).match(/https:\/\/[^\s<>，。]+/)?.[0]??"");
 for(let i=0;i<4&&url.hostname==="163cn.tv";i++){
  if(!/^\/[\w-]+\/?$/.test(url.pathname)||url.username||url.password||url.port)throw new Error("Invalid invitation");
  const response=await nativeFetch(url,{redirect:"manual",signal:AbortSignal.timeout(10000)});
  const location=response.headers.get("location");
  if(!location)throw new Error("Expired invitation");
  url=new URL(location,url);
 }
 if(url.protocol!=="https:"||url.hostname!=="st.music.163.com"||url.username||url.password||url.port||!/^\/listen-together\/share\/(?:index\.html)?$/.test(url.pathname))throw new Error("Invalid invitation");
 url.pathname="/listen-together/share/";
 return url.href;
}
async function attachRoom(id){
 room=id;beatAt=0;retryAt=0;lastLine="";
 const status=await observe(false);
 out("JOIN_RESULT",status);
 await connectNim();
}
async function login(input){
 if(controller)throw new Error("Controller already signed in");
 mainId=String(input.mainId??"");
 if(!/^\d+$/.test(mainId))throw new Error("Sign in to Cloudy first");
 qrMade=false;scanned=false;
 let account=null;
 if(input.session){secrets.set("cookies",input.session);try{account=await plugin.account()}catch{secrets.clear()}}
 if(!account)account=await plugin.signIn();
 if(account.id===mainId){secrets.clear();state.clear();throw new Error("请使用不同于主账号的小号")}
 controller=account.id;
 out("CONTROLLER_SIGNED_IN",{name:account.name??"",session:secrets.get("cookies")??""});
 const status=await together.status({});
 if(status.room?.id&&status.room.users?.some(u=>u.id===mainId))await attachRoom(status.room.id);
}
async function transfer(input){
 await observe(false);
 if(!room||!command)throw new Error("No playback state");
 const queue=input.queue;
 if(!Array.isArray(queue)||!queue.length||queue.length>500||queue.some(id=>!/^\d+$/.test(id))||!queue.includes(input.song))throw new Error("当前队列无法同步")
 const mode=["ORDER_LOOP","SINGLE_LOOP","RANDOM"].includes(input.mode)?input.mode:"ORDER_LOOP";
 if(JSON.stringify(queue)!==JSON.stringify(latest?.list?.display)||mode!==latest?.list?.mode||mode==="RANDOM"&&JSON.stringify(input.random)!==JSON.stringify(latest?.list?.random)){
  await together.replace({room,list:{display:queue,random:input.random,mode,versions:latest?.list?.versions??[]}});
 }
 if(command.song!==input.song)await sendReport({type:"GOTO",song:input.song,former:command.song,playing:input.playing,progress:0});
 await sendReport({type:input.playing?"PLAY":"PAUSE",song:input.song,former:input.song,playing:input.playing,progress:input.progress});
 if(input.playing&&input.progress>1000)await sendReport({type:"PROGRESS",song:input.song,former:input.song,playing:true,progress:input.progress});
 out("TRANSFERRED",{song:input.song,playing:input.playing,progress:input.progress});
}
async function handle(input){
 switch(input.action){
  case "login":await login(input);break;
  case "join":{
   if(room)throw new Error("A test room is already active");
   const inv=await together.parse({text:await normalizeInvite(input.link)});
   if(inv.inviter!==mainId)throw new Error("Invitation does not match the primary account");
   const s=await together.status({});
   if(s.room&&s.room.id!==inv.room)throw new Error("Controller already has another room");
   const check=await together.check({room:inv.room});
   out("ROOM_CHECK",{joinable:check.joinable,type:check.type,status:check.status});
   if(!s.room){
    if(!check.joinable)throw new Error("Room is not joinable");
    const joined=await together.accept({room:inv.room,inviter:mainId});
    if(joined.id&&joined.id!==inv.room)throw new Error("Unexpected room");
   }
   await attachRoom(inv.room);
   break;
  }
  case "connect":await connectNim();break;
  case "transfer":await transfer(input);break;
  case "leave":if(room){await together.end({room});room=undefined;await transport.disconnect();out("ROOM_ENDED")};break;
  case "snapshot":out("SNAPSHOT",{http:await observe(),nim:nimSummary()});break;
  case "play":
  case "pause":{
   await observe(false);
   if(!room||!command)throw new Error("No playback state");
   const playing=input.action==="play";
   await sendReport({type:playing?"PLAY":"PAUSE",song:command.song,former:command.song,playing,progress:currentProgress()});
   break;
  }
  case "seek":{
   await observe(false);
   if(!room||!command||!Number.isInteger(input.ms)||input.ms<0)throw new Error("Invalid seek");
   await sendReport({type:"PROGRESS",song:command.song,former:command.song,playing:command.playing,progress:input.ms});
   break;
  }
  case "goto":{
   await observe(false);
   if(!room||!command)throw new Error("No playback state");
   const target=input.song||latest?.list?.display?.find(id=>id!==command.song);
   if(!target||!latest?.list?.display?.includes(target))throw new Error("Target is not in the shared queue");
   await sendReport({type:"GOTO",song:target,former:command.song,playing:true,progress:0});
   break;
  }
  case "stop":await cleanup(input.end===true);out("STOPPED");process.exit(0);break;
  default:throw new Error("Unknown action");
 }
}
try{
 const rl=createInterface({input:process.stdin,terminal:false});
 rl.on("line",line=>{
  if(!line.trim())return;
  pending=pending.then(async()=>{
   busy=true;
   try{await handle(JSON.parse(line))}
   catch(err){out("ACTION_ERROR",safeError(err))}
   finally{busy=false}
  });
 });
 rl.on("close",()=>{void cleanup(false).finally(()=>process.exit(0))});
 interval=setInterval(async()=>{
  if(!running||!room||busy)return;
  busy=true;try{await observe()}catch(err){out("POLL_ERROR",safeError(err))}finally{busy=false}
 },2500);
}catch(err){
 out("PROBE_ERROR",safeError(err));await cleanup();process.exitCode=1;
}
