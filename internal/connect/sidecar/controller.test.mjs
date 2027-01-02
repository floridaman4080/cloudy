import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { copyFile, mkdir, mkdtemp, rm, unlink, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const plugin = `
import { existsSync } from "node:fs";
let active=process.env.CLOUDY_TEST_EXISTING_ROOM, command, list={display:["1","2"],mode:"ORDER_LOOP",versions:[{user:"1",version:10}]}, delayedVersions, initSkipped=false, phoneSkipped=false,sameSongReset=false;
if(active){
 globalThis.testRoom=active;
 command={song:"1",playing:true,progress:10000,type:"PLAY",user:"1",serverSeq:Date.now()-5000};
}
export async function account() {
 if(host.secrets.get("cookies")==='{"MUSIC_U":"primary-fixture"}')return {id:"1",name:"Main"};
 return host.secrets.get("cookies")==='synthetic-session'?{id:"2",name:"Controller"}:null;
}
export async function signIn() {
 host.secrets.set("cookies", '{"MUSIC_U":"synthetic"}');
 return {id:"2",name:"Controller"};
}
export const cloudy = {together:{
 async parse({text}) {const u=new URL(text);return {room:u.searchParams.get("room"),inviter:"1"}},
 async status() {
  if(!active||existsSync(process.env.CLOUDY_TEST_ROOM_MISSING))return {status:"IDLE"};
  await fetch("https://music.163.com/eapi/listen/together/status/get");
  return {status:"CONNECTED",room:{id:active,creator:"1",users:[{id:"1"},{id:"2"}]}};
 },
 async check() {return {joinable:true}},
 async accept({room}) {
  active=room;
  globalThis.testRoom=room;
  command={song:"1",playing:true,progress:0,type:"PLAY",user:"1",serverSeq:1};
  list={display:["1","2"],mode:"ORDER_LOOP",versions:[{user:"1",version:10}]};
  return {id:room};
 },
 async sync() {
  await fetch("https://music.163.com/eapi/listen/together/sync/playlist/get");
  const result={command,list};
  if(delayedVersions){list={...list,versions:delayedVersions};delayedVersions=undefined;}
  return result;
 },
 async replace(input) {
  const oldVersion=list.versions?.find(v=>v.user==="2")?.version??0;
  const newVersion=input.list.versions.find(v=>v.user==="2")?.version;
  const phoneVersion=input.list.versions.find(v=>v.user==="1")?.version;
  if(newVersion!==oldVersion+1||phoneVersion!==10)throw Error("playlist version did not advance or lost phone version");
  if(input.list.display.length===6){
   // NetEase can return the new songs before the new version is visible.
   delayedVersions=input.list.versions;
   list={...input.list,versions:list.versions};
  }else{list=input.list;}
 },
 async heartbeat() {return {next:5000}},
 async send({report}) {
  if(globalThis.testPrimaryDone&&host.secrets.get("cookies")!=='{"MUSIC_U":"synthetic"}')throw Error("controller account was replaced by the main account");
  command={...report,user:"2",clientSeq:report.seq,serverSeq:Date.now()};
  globalThis.testEcho({senderId:"2",songId:report.song,commandType:report.type,
   progressMs:report.progress,playStatus:report.playing?"PLAY":"PAUSE",
   clientSeq:report.seq,serverSeq:command.serverSeq,receivedAtMs:Date.now()});
  if(!sameSongReset&&report.type==="PLAY"&&process.env.CLOUDY_TEST_NATIVE_SAME_RESET){
   sameSongReset=true;
   setTimeout(()=>{
    command={user:"2",type:"PLAY",song:report.song,former:report.song,playing:true,progress:0,serverSeq:Date.now()};
    globalThis.testEcho({senderId:"2",songId:report.song,formerSongId:report.song,commandType:"PLAY",progressMs:0,playStatus:"PLAY",serverSeq:command.serverSeq,receivedAtMs:Date.now()});
   },2000);
  }
  if(!initSkipped&&report.type==="PLAY"&&process.env.CLOUDY_TEST_NATIVE_INIT_SKIP&&
    process.env.CLOUDY_TEST_NATIVE_FM&&existsSync(process.env.CLOUDY_TEST_NATIVE_FM)){
   initSkipped=true;
   // The room accepts the selected FM song, then its initialization
   // prepends three recommendations and plays the new first track.
   setTimeout(()=>{
    list={...list,display:["7","8","9",...list.display]};
    command={user:"2",type:"PLAY",song:"7",former:report.song,playing:true,progress:0,serverSeq:Date.now()};
    globalThis.testEcho({senderId:"2",songId:"7",formerSongId:report.song,commandType:"PLAY",
     progressMs:0,playStatus:"PLAY",serverSeq:command.serverSeq,receivedAtMs:Date.now()});
   },750);
  }
  if(!phoneSkipped&&report.type==="PLAY"&&report.song==="3"&&initSkipped){
   phoneSkipped=true;
   setTimeout(()=>{
    command={user:"1",type:"NEXT",song:"4",former:"3",playing:true,progress:0,serverSeq:Date.now()};
    globalThis.testEcho({senderId:"1",songId:"4",formerSongId:"3",commandType:"NEXT",
     progressMs:0,playStatus:"PLAY",serverSeq:command.serverSeq,receivedAtMs:Date.now()});
   },650);
  }
 },
 async end() {active=undefined},
}};
`;

const transport = `
export class NeteaseRealtimeTransport {
 connected=false;
 constructor(_enabled,_options,fn) {globalThis.testEcho=fn}
 getStatus(){return {connected:this.connected}}
 async connect(){this.connected=true}
 async disconnect(){this.connected=false}
 async shutdown(){this.connected=false}
}
`;

const preload = `
import { existsSync } from "node:fs";
globalThis.fetch=async (url)=>{
 const u=new URL(url);
 if(u.pathname==="/api/middle/im/token/get"){
  return Response.json({code:200,data:{accId:"2",token:"test-token",addr:[]}});
 }
 if(u.pathname==="/eapi/listen/together/status/get"){
  return Response.json({data:{roomInfo:{roomId:globalThis.testRoom,chatRoomId:"123"}}});
 }
 if(u.pathname==="/eapi/listen/together/sync/playlist/get"){
  const active=process.env.CLOUDY_TEST_NATIVE_FM&&existsSync(process.env.CLOUDY_TEST_NATIVE_FM);
  return Response.json({data:{playlist:{listMode:active?"FM":"",listModeParam:active?JSON.stringify({fmRcmdUid:1,listMode:"FM"}):null}}});
 }
 throw new Error("Unexpected fixture request");
};
`;

test("the sidecar confirms playback, recovers the same room, and resets when joining a new room", {timeout: 15000}, async t=>{
 const dir=await mkdtemp(join(tmpdir(),"cloudy-connect-test-"));
 t.after(()=>rm(dir,{recursive:true,force:true}));
 const nim=join(dir,"nim-runtime");
 await mkdir(nim);
 await Promise.all([
  copyFile(new URL("./controller.mjs",import.meta.url),join(dir,"controller.mjs")),
  writeFile(join(dir,"package.json"),'{"type":"module"}'),
  writeFile(join(dir,"index.js"),plugin),
  writeFile(join(dir,"preload.mjs"),preload),
  writeFile(join(nim,"realtimeTransport.js"),transport),
 ]);
 const missing=join(dir,"room-missing");
 const nativeFM=join(dir,"native-fm");
 const child=spawn(process.execPath,["--import",pathToFileURL(join(dir,"preload.mjs")).href,join(dir,"controller.mjs")],{stdio:["pipe","pipe","inherit"],env:{...process.env,CLOUDY_TEST_ROOM_MISSING:missing,CLOUDY_TEST_NATIVE_FM:nativeFM,CLOUDY_TEST_NATIVE_INIT_SKIP:"1"}});
 const closed=once(child,"close");
 t.after(async()=>{child.kill();await closed});
 const lines=createInterface({input:child.stdout})[Symbol.asyncIterator]();
 const send=(input)=>child.stdin.write(JSON.stringify(input)+"\n");
 const observed=[];
 let lastSnapshot;
 const read=async kind=>{
  for(;;){
   const {value,done}=await lines.next();
   assert.equal(done,false,`sidecar exited before ${kind}`);
   const match=/^PROBE (\S+) (.+)$/.exec(value);
   if(!match)continue;
   const [,event,data]=match;
   const payload=JSON.parse(data);
   observed.push(event);
   if(event==="HTTP_OBSERVED")lastSnapshot=payload;
   if(event===kind)return payload;
   assert.notEqual(event,"ACTION_ERROR",payload.message);
  }
 };
 const joinRoom=(room,id)=>send({action:"join",id,link:`https://st.music.163.com/listen-together/share/?room=${room}`});
 send({action:"login",mainId:"1",id:1});
 await read("CONTROLLER_SIGNED_IN");
 joinRoom("first",2);
 assert.equal((await read("JOIN_RESULT")).command.song,"1");
 assert.equal((await read("NIM_STATUS")).connected,true);
 send({action:"pause",song:"2",id:3});
 assert.equal((await read("ACTION_ERROR")).id,3);
 send({action:"transfer",id:4,queue:["1","2"],random:[],mode:"ORDER_LOOP",song:"2",playing:true,progress:2000,observedAt:Date.now()-1500,duration:120000});
 const transferred=await read("TRANSFERRED");
 assert.equal(transferred.id,4);
 assert.equal(transferred.song,"2");
 assert.equal(transferred.actor,"controller");
 assert.equal(transferred.playing,true);
 assert.ok(transferred.progress>=3500);
 assert.equal(observed.includes("CONFIRMED"),false);
 // A delayed command from the other computer is rejected after observing
 // the room, before it has the opportunity to report playback.
 send({action:"seek",id:40,ms:100,expectedRoom:"first",expectedSeq:1});
 assert.equal((await read("ACTION_ERROR")).id,40);
 const beforeQueue=observed.filter(event=>event==="NIM_EVENT").length;
 // An old build may already have uploaded the right list without adding
 // the controller's version. Repair it without issuing playback commands.
 send({action:"queue",id:10,queue:["1","2"],random:[],mode:"ORDER_LOOP",song:"2",repairVersion:true});
 assert.deepEqual(await read("QUEUE_SYNCED"),{id:10,applied:true});
 assert.equal(lastSnapshot.controllerVersion,1);
 send({action:"queue",id:8,queue:["1","2","3","4","5"],random:[],mode:"ORDER_LOOP",song:"2"});
 assert.deepEqual(await read("QUEUE_SYNCED"),{id:8,applied:true});
 assert.deepEqual(lastSnapshot.queue,["1","2","3","4","5"]);
 assert.equal(lastSnapshot.controllerVersion,2);
 assert.equal(lastSnapshot.command.song,"2");
 assert.equal(lastSnapshot.command.serverSeq,transferred.serverSeq);
 assert.equal(observed.filter(event=>event==="NIM_EVENT").length,beforeQueue);
 // If the phone moved outside the proposed list, do not replace it.
 send({action:"queue",id:9,queue:["1","3"],random:[],mode:"ORDER_LOOP",song:"1"});
 assert.deepEqual(await read("QUEUE_SYNCED"),{id:9,applied:false});
 assert.deepEqual(lastSnapshot.queue,["1","2","3","4","5"]);
 // The next genuine radio batch advances the controller's version again.
 send({action:"queue",id:11,queue:["1","2","3","4","5","6"],random:[],mode:"ORDER_LOOP",song:"2"});
 assert.deepEqual(await read("QUEUE_SYNCED"),{id:11,applied:false});
 assert.equal(lastSnapshot.controllerVersion,2);
 assert.equal(lastSnapshot.controllerVersionPending,true);
 send({action:"snapshot",id:12});
 await read("SNAPSHOT");
 assert.equal(lastSnapshot.controllerVersion,3);
 assert.equal(lastSnapshot.controllerVersionPending,false);
 assert.equal(lastSnapshot.command.serverSeq,transferred.serverSeq);
 // The main account has activated native FM. A playback transfer must
 // use the existing list even if Cloudy's older local list is shorter.
 await writeFile(nativeFM,"");
 send({action:"transfer",id:13,nativeFM:true,nativeInit:true,queue:["1","2"],random:[],mode:"ORDER_LOOP",song:"2",playing:true,progress:5000});
 assert.equal((await read("TRANSFERRED")).song,"2");
 assert.equal(lastSnapshot.listMode,"FM");
 assert.equal(lastSnapshot.fmOwner,"phone-main");
 assert.equal(lastSnapshot.controllerVersion,3);
 assert.equal(lastSnapshot.command.song,"2");
 assert.deepEqual(lastSnapshot.queue,["7","8","9","1","2","3","4","5","6"]);
 // A real phone selection during initialization must still be honored.
 send({action:"transfer",id:14,nativeFM:true,nativeInit:true,queue:["3","4"],random:[],mode:"ORDER_LOOP",song:"3",playing:true,progress:0});
 assert.equal((await read("TRANSFERRED")).song,"3");
 assert.equal(lastSnapshot.command.song,"4");
 assert.equal(lastSnapshot.command.actor,"phone-main");
 send({action:"transfer",id:15,nativeFM:true,queue:["1","2"],random:[],mode:"ORDER_LOOP",song:"2",playing:true,progress:0});
 assert.equal((await read("TRANSFERRED")).song,"2");
 await unlink(nativeFM);
 await writeFile(missing,"");
 assert.equal((await read("ROOM_ENDED")).recovering,true);
 await unlink(missing);
 assert.equal((await read("JOIN_RESULT")).command.song,"2");
 assert.equal((await read("NIM_STATUS")).connected,true);
 send({action:"pause",song:"2",id:5});
 assert.equal((await read("CONFIRMED")).id,5);
 send({action:"leave",id:6});
 assert.equal((await read("ROOM_ENDED")).recovering,false);
 send({action:"join-room",id:7,room:"second",inviter:"3"});
 assert.equal((await read("ACTION_ERROR")).id,7);
 send({action:"join-room",id:8,room:"second",inviter:"1"});
 const joined=await read("JOIN_RESULT");
 assert.equal(joined.roomId,"second");
 assert.equal(joined.mainPresent,true);
 assert.equal(joined.controllerPresent,true);
 assert.equal(joined.command.song,"1");
 assert.equal(joined.command.serverSeq,1);
 send({action:"stop"});
 await read("STOPPED");
 assert.equal((await closed)[0],0);
});

test("saved login discovers an existing room and rejects a different room without accepting an invitation", {timeout: 10000}, async t=>{
 const dir=await mkdtemp(join(tmpdir(),"cloudy-connect-restart-"));
 t.after(()=>rm(dir,{recursive:true,force:true}));
 const nim=join(dir,"nim-runtime");
 await mkdir(nim);
 await Promise.all([
  copyFile(new URL("./controller.mjs",import.meta.url),join(dir,"controller.mjs")),
  writeFile(join(dir,"package.json"),'{"type":"module"}'),
  writeFile(join(dir,"index.js"),plugin),
  writeFile(join(dir,"preload.mjs"),preload),
  writeFile(join(nim,"realtimeTransport.js"),transport),
 ]);
 for(const [expected,session,kind] of [["persisted","synthetic-session","JOIN_RESULT"],["ordinary","synthetic-session","ROOM_NOT_FOUND"],["persisted","expired","ACTION_ERROR"]]){
  const child=spawn(process.execPath,["--import",pathToFileURL(join(dir,"preload.mjs")).href,join(dir,"controller.mjs")],{stdio:["pipe","pipe","inherit"],env:{...process.env,CLOUDY_TEST_EXISTING_ROOM:"persisted",CLOUDY_TEST_ROOM_MISSING:join(dir,"missing")}});
  const closed=once(child,"close");
  t.after(async()=>{child.kill();await closed});
  const lines=createInterface({input:child.stdout})[Symbol.asyncIterator]();
  child.stdin.write(JSON.stringify({action:"login",id:1,mainId:"1",expectedRoom:expected,session,restoreOnly:true})+"\n");
  for(;;){
   const {value,done}=await lines.next();
   assert.equal(done,false);
   const match=/^PROBE (\S+) (.+)$/.exec(value);
   if(!match)continue;
   const [,event,data]=match;
   assert.notEqual(event,"QR");
   assert.notEqual(event,"ROOM_CHECK");
   if(event===kind){
    if(kind==="JOIN_RESULT"){
     assert.equal(JSON.parse(data).roomId,"persisted");
     assert.equal(JSON.parse(data).command.progress,10000);
     assert.ok(Date.now()-JSON.parse(data).command.observedAt>=4500);
    }
    break;
   }
   assert.notEqual(event,"ACTION_ERROR");
  }
  child.stdin.end(JSON.stringify({action:"stop"})+"\n");
  assert.equal((await closed)[0],0);
 }
});

test("hub native FM re-entry publishes on the main account and resumes controller playback", {timeout: 12000}, async t=>{
 const dir=await mkdtemp(join(tmpdir(),"cloudy-hub-native-fm-"));
 t.after(()=>rm(dir,{recursive:true,force:true}));
 const nim=join(dir,"nim-runtime"), nativeFM=join(dir,"native-fm");
 await mkdir(nim);
 const adapter=`
 import { writeFileSync } from "node:fs";
 export async function replaceNativeFMRoom({user,room,list}){
  if(host.secrets.get("cookies")!=='{\"MUSIC_U\":\"primary-fixture\"}'||user!=="1"||room!=="persisted"||list.versions.find(v=>v.user==="1")?.version!==11)
   throw Error("native FM publication did not use the main session and next main list version");
  writeFileSync(process.env.CLOUDY_TEST_NATIVE_FM,"");
  globalThis.testPrimaryDone=true;
 }
 `;
 await Promise.all([
  copyFile(new URL("./controller.mjs",import.meta.url),join(dir,"controller.mjs")),
  writeFile(join(dir,"package.json"),'{"type":"module"}'),
  writeFile(join(dir,"index.js"),plugin),
  writeFile(join(dir,"netease_native_fm.js"),adapter),
  writeFile(join(dir,"preload.mjs"),preload),
  writeFile(join(nim,"realtimeTransport.js"),transport),
 ]);
 const child=spawn(process.execPath,["--import",pathToFileURL(join(dir,"preload.mjs")).href,join(dir,"controller.mjs")],{stdio:["pipe","pipe","inherit"],env:{...process.env,CLOUDY_TEST_EXISTING_ROOM:"persisted",CLOUDY_TEST_ROOM_MISSING:join(dir,"missing"),CLOUDY_TEST_NATIVE_FM:nativeFM,CLOUDY_TEST_NATIVE_SAME_RESET:"1"}});
 const closed=once(child,"close");
 t.after(async()=>{child.kill();await closed});
 const lines=createInterface({input:child.stdout})[Symbol.asyncIterator]();
 const send=input=>child.stdin.write(JSON.stringify(input)+"\n");
 let lastSnapshot;
 const read=async kind=>{
  for(;;){
   const {value,done}=await lines.next();assert.equal(done,false);
   const match=/^PROBE (\S+) (.+)$/.exec(value);if(!match)continue;
   const [,name,data]=match,payload=JSON.parse(data);
   if(name==="HTTP_OBSERVED")lastSnapshot=payload;
   if(name===kind)return payload;
   assert.notEqual(name,"ACTION_ERROR",payload.message);
  }
 };
 send({action:"login",mainId:"1",id:1});
 await read("CONTROLLER_SIGNED_IN");
 const joined=await read("JOIN_RESULT");
 await read("NIM_STATUS");
 assert.equal(joined.listMode,"");
 send({action:"transfer",id:2,expectedRoom:"persisted",expectedSeq:joined.command.serverSeq,primarySession:'{"MUSIC_U":"primary-fixture"}',nativeFM:true,nativeInit:true,queue:["1","2"],random:[],mode:"ORDER_LOOP",song:"2",playing:true,progress:0});
 const result=await read("TRANSFERRED");
 assert.equal(result.song,"2");
 assert.equal(result.actor,"controller");
 assert.ok(result.progress>=1400,"native initialization restarted the current song at zero");
 assert.equal(lastSnapshot.listMode,"FM");
 assert.equal(lastSnapshot.fmOwner,"phone-main");
 // A stale ordinary-list command cannot erase the native room mode.
 send({action:"queue",id:3,expectedRoom:"persisted",expectedSeq:result.serverSeq,queue:["2","3"],random:[],mode:"ORDER_LOOP",song:"2"});
 assert.equal((await read("ACTION_ERROR")).id,3);
 send({action:"queue",id:4,expectedRoom:"persisted",expectedSeq:result.serverSeq,queue:["1","2"],random:[],mode:"ORDER_LOOP",song:"2",repairVersion:true});
 assert.deepEqual(await read("QUEUE_SYNCED"),{id:4,applied:true});
 assert.equal(lastSnapshot.listMode,"FM");
 send({action:"stop"});
 await read("STOPPED");
 assert.equal((await closed)[0],0);
});
