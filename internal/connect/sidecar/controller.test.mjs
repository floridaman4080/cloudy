import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { copyFile, mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const plugin = `
let active, command;
export async function signIn() {
 host.secrets.set("cookies", '{"MUSIC_U":"synthetic"}');
 return {id:"2",name:"Controller"};
}
export const cloudy = {together:{
 async parse({text}) {const u=new URL(text);return {room:u.searchParams.get("room"),inviter:"1"}},
 async status() {
  if(!active)return {status:"IDLE"};
  await fetch("https://music.163.com/eapi/listen/together/status/get");
  return {status:"CONNECTED",room:{id:active,users:[{id:"1"},{id:"2"}]}};
 },
 async check() {return {joinable:true}},
 async accept({room}) {
  active=room;
  globalThis.testRoom=room;
  command={song:"1",playing:true,progress:0,type:"PLAY",user:"1",serverSeq:1};
  return {id:room};
 },
 async sync() {return {command,list:{display:["1","2"],mode:"ORDER_LOOP"}}},
 async heartbeat() {return {next:5000}},
 async send({report}) {
  command={...report,user:"2",clientSeq:report.seq,serverSeq:Date.now()};
  globalThis.testEcho({senderId:"2",songId:report.song,commandType:report.type,
   progressMs:report.progress,playStatus:report.playing?"PLAY":"PAUSE",
   clientSeq:report.seq,serverSeq:command.serverSeq,receivedAtMs:Date.now()});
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
globalThis.fetch=async (url)=>{
 const u=new URL(url);
 if(u.pathname==="/api/middle/im/token/get"){
  return Response.json({code:200,data:{accId:"2",token:"test-token",addr:[]}});
 }
 if(u.pathname==="/eapi/listen/together/status/get"){
  return Response.json({data:{roomInfo:{roomId:globalThis.testRoom,chatRoomId:"123"}}});
 }
 throw new Error("Unexpected fixture request");
};
`;

test("the sidecar correlates final results and resets playback when joining a new room", {timeout: 10000}, async t=>{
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
 const child=spawn(process.execPath,["--import",pathToFileURL(join(dir,"preload.mjs")).href,join(dir,"controller.mjs")],{stdio:["pipe","pipe","inherit"]});
 const closed=once(child,"close");
 t.after(async()=>{child.kill();await closed});
 const lines=createInterface({input:child.stdout})[Symbol.asyncIterator]();
 const send=(input)=>child.stdin.write(JSON.stringify(input)+"\n");
 const observed=[];
 const read=async kind=>{
  for(;;){
   const {value,done}=await lines.next();
   assert.equal(done,false,`sidecar exited before ${kind}`);
   const match=/^PROBE (\S+) (.+)$/.exec(value);
   if(!match)continue;
   const [,event,data]=match;
   const payload=JSON.parse(data);
   observed.push(event);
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
 send({action:"transfer",id:4,queue:["1","2"],random:[],mode:"ORDER_LOOP",song:"2",playing:true,progress:2000});
 assert.deepEqual(await read("TRANSFERRED"),{id:4,song:"2"});
 assert.equal(observed.includes("CONFIRMED"),false);
 send({action:"pause",song:"2",id:5});
 assert.equal((await read("CONFIRMED")).id,5);
 send({action:"leave",id:6});
 await read("ROOM_ENDED");
 joinRoom("second",7);
 const joined=await read("JOIN_RESULT");
 assert.equal(joined.command.song,"1");
 assert.equal(joined.command.serverSeq,1);
 send({action:"stop"});
 await read("STOPPED");
 assert.equal((await closed)[0],0);
});
