import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';
import {createHash} from 'node:crypto';
import {fileURLToPath} from 'node:url';
const source=fs.readFileSync(process.argv[2]||fileURLToPath(new URL('../gateway/redirect.html',import.meta.url)),'utf8').match(/<script>([\s\S]*?)<\/script>/)[1];
function page(targets,plans,options={},behavior={}){
 const calls=[],reports=[],api=[];let selected;
 const storage=behavior.storage||new Map(),tickets=new Map();
 const address=name=>/^https?:/.test(name)?name:`https://${name.toLowerCase()}.example/`;
 const names=new Map(targets.map(name=>[address(name),name]));
 const settings={timeout:100,redirectDelay:0,parallelism:1,mode:'reachability',...options,entry:{challenge:'/_gateway/challenge',targets:'/_gateway/targets'}};
 const listeners=new Map(),attributes=new Map();
 const button={disabled:true,textContent:'点击进入',addEventListener:(name,callback)=>listeners.set(name,callback),setAttribute:(name,value)=>attributes.set(name,value),removeAttribute:name=>attributes.delete(name)};
 const context={AbortController,setTimeout,clearTimeout,URL,localStorage:{getItem:key=>storage.get(key)||null,setItem:(key,value)=>storage.set(key,value),removeItem:key=>storage.delete(key)},document:{getElementById:id=>{assert.equal(id,'enter');return button}},location:{host:'example.com',replace:url=>{selected=names.get(url)||url}},fetch:(url,init)=>{
  if(url==='/log_fail'){reports.push(JSON.parse(init.body));return Promise.resolve({ok:true})}
  if(url.startsWith('/_gateway/')){
   api.push(url);
   if(behavior.apiFailure==='network')return Promise.reject(new Error('network'));
   if(behavior.apiFailure==='body')return Promise.resolve({ok:true,json:async()=>{throw new TypeError('disconnected response body')}});
   if(behavior.apiFailure)return Promise.resolve({ok:false,status:behavior.apiFailure});
   const body=JSON.parse(init.body);
   if(url==='/_gateway/challenge'){
    const token=`ticket-${tickets.size}`,challenge={token,nonce:'0'.repeat(32),bits:12,expires:Math.floor(Date.now()/1000)+90};
    tickets.set(token,{challenge,offset:Number(body.cursor||0)});
    return Promise.resolve({ok:true,json:async()=>challenge});
   }
   const ticket=tickets.get(body.token);assert.ok(ticket,'unknown ticket');
   const hash=createHash('sha256').update(`${ticket.challenge.nonce}:${body.solution}`).digest();
   assert.equal(hash.readUInt32BE(0)>>>20,0,'browser produced invalid proof');
   const size=behavior.batchSize||3,end=Math.min(ticket.offset+size,targets.length);
   return Promise.resolve({ok:true,json:async()=>({urls:targets.slice(ticket.offset,end).map(address),next:end<targets.length?String(end):'',options:settings})});
  }
  const name=names.get(url)||url;calls.push(name);const p=plans[name];return new Promise((resolve,reject)=>{const timer=setTimeout(()=>p?.fail||!p?reject(new Error('network')):resolve({ok:p.ok!==false,status:p.status??200}),p?.delay||0);init.signal.addEventListener('abort',()=>{clearTimeout(timer);reject(new Error('aborted'))},{once:true})})
 }};
 const script=source.replace('/*GATEWAY_URLS*/[]','[]').replace('/*GATEWAY_OPTIONS*/{}',JSON.stringify(settings));
 vm.runInNewContext(script,context);
 // Preserve the existing assertions' symbolic target names in telemetry too.
 const normalize=()=>{for(const report of reports)report.failed_urls=report.failed_urls.map(url=>names.get(url)||url)};
 return {calls,reports,api,storage,button,attributes,get selected(){return selected},click:async(isTrusted=true)=>{await listeners.get('click')({isTrusted});normalize()}};
}
async function scenario(targets,plans,options={}){
 const p=page(targets,plans,options);
 await p.click();await new Promise(resolve=>setTimeout(resolve,5));return p;
}
test('loading and synthetic clicks do not probe, report, or navigate',async()=>{
 const p=page(['A'],{A:{delay:1}},{budget:10});
 assert.equal(p.button.disabled,false);
 await p.click(false);
 await new Promise(resolve=>setTimeout(resolve,20));
 assert.deepEqual(p.calls,[]);assert.deepEqual(p.reports,[]);assert.deepEqual(p.api,[]);assert.equal(p.selected,undefined);
 await p.click();await new Promise(resolve=>setTimeout(resolve,5));
 assert.equal(p.selected,'A');
});
test('repeated clicks cannot start concurrent selections or navigate twice',async()=>{
 const p=page(['A'],{A:{delay:20}});
 const first=p.click();assert.equal(p.button.disabled,true);assert.equal(p.attributes.get('aria-busy'),'true');
 await p.click();await first;await new Promise(resolve=>setTimeout(resolve,5));await p.click();
 assert.deepEqual(p.calls,['A']);assert.equal(p.selected,'A');assert.equal(p.button.textContent,'点击进入');
});
test('failed selections can be retried only with another trusted click',async()=>{
 const plans={A:{delay:1,fail:true}},p=page(['A'],plans);
 await p.click();assert.equal(p.button.disabled,false);assert.equal(p.attributes.has('aria-busy'),false);assert.equal(p.selected,undefined);
 plans.A={delay:1};await p.click(false);assert.deepEqual(p.calls,['A']);
 await p.click();await new Promise(resolve=>setTimeout(resolve,5));
 assert.equal(p.selected,'A');assert.deepEqual(p.calls,['A','A']);assert.equal(p.reports.length,1);
});
test('parallel probes retain original priority',async()=>{const r=await scenario(['A','B','C'],{A:{delay:20},B:{delay:1},C:{delay:1}},{parallelism:2});assert.equal(r.selected,'A');assert.deepEqual(r.calls,['A','B']);assert.equal(r.reports.length,0)});
test('lower-priority success is used after earlier failure',async()=>{const r=await scenario(['A','B','C'],{A:{delay:20,fail:true},B:{delay:1},C:{delay:1}},{parallelism:2});assert.equal(r.selected,'B');assert.deepEqual(r.reports[0].failed_urls,['A']);assert.deepEqual(r.calls,['A','B'])});
test('total budget does not report never-attempted targets',async()=>{const r=await scenario(['A','B'],{A:{delay:200},B:{delay:1}},{budget:10});assert.equal(r.selected,undefined);assert.deepEqual(r.calls,['A']);assert.deepEqual(r.reports[0].failed_urls,['A']);assert.equal(r.reports[0].failures[0].reason,'budget_timeout')});
test('HTTP mode rejects error status and selects a healthy target',async()=>{const r=await scenario(['A','B'],{A:{delay:1,ok:false,status:503},B:{delay:1}},{mode:'http'});assert.equal(r.selected,'B');assert.equal(r.reports[0].failures[0].status,503)});
test('reachability mode preserves opaque response behavior',async()=>{const r=await scenario(['A'],{A:{delay:1,ok:false,status:0}});assert.equal(r.selected,'A')});
test('empty and all-failed mappings stay on the entry button and allow retry',async()=>{const empty=await scenario([],{});assert.equal(empty.selected,undefined);assert.equal(empty.calls.length,0);assert.equal(empty.button.disabled,false);const failed=await scenario(['A','B'],{A:{delay:1,fail:true},B:{delay:1,fail:true}});assert.equal(failed.selected,undefined);assert.equal(failed.reports.length,1);assert.deepEqual(failed.reports[0].failed_urls,['A','B']);assert.equal(failed.button.disabled,false)});
test('each next batch requires fresh work and reports are aggregated once',async()=>{
 const p=page(['A','B','C','D'],{A:{fail:true},B:{fail:true},C:{fail:true},D:{delay:1}},{},{batchSize:2});
 await p.click();await new Promise(resolve=>setTimeout(resolve,5));
 assert.equal(p.selected,'D');assert.deepEqual(p.calls,['A','B','C','D']);
 assert.deepEqual(p.api,['/_gateway/challenge','/_gateway/targets','/_gateway/challenge','/_gateway/targets']);
 assert.equal(p.reports.length,1);assert.deepEqual(p.reports[0].failed_urls,['A','B','C']);
 const saved=JSON.parse(p.storage.get('gateway.emergency.v1'));assert.equal(saved.url,'https://d.example/');assert.equal(Object.keys(saved).length,2);
});
test('network outages use only the one saved emergency address without extending its expiry',async()=>{
 const storage=new Map([['gateway.emergency.v1',JSON.stringify({url:'https://a.example/',expires:Date.now()+60000})]]),before=storage.get('gateway.emergency.v1');
 const p=page(['A'],{A:{delay:1}},{},{storage,apiFailure:'network'});
 await p.click();await new Promise(resolve=>setTimeout(resolve,5));
 assert.equal(p.selected,'A');assert.deepEqual(p.calls,['A']);assert.equal(storage.get('gateway.emergency.v1'),before);
});
test('response-body network failures can also use the emergency address',async()=>{
 const storage=new Map([['gateway.emergency.v1',JSON.stringify({url:'https://a.example/',expires:Date.now()+60000})]]);
 const p=page(['A'],{A:{delay:1}},{},{storage,apiFailure:'body'});await p.click();await new Promise(resolve=>setTimeout(resolve,5));
 assert.equal(p.selected,'A');assert.deepEqual(p.calls,['A']);
});
test('denials and rate limits cannot fall back to cached addresses',async()=>{
 for(const status of [403,404,409,429]){
  const storage=new Map([['gateway.emergency.v1',JSON.stringify({url:'https://a.example/',expires:Date.now()+60000})]]);
  const p=page(['A'],{A:{delay:1}},{},{storage,apiFailure:status});await p.click();
  assert.equal(p.selected,undefined);assert.deepEqual(p.calls,[]);assert.equal(p.button.disabled,false);
 }
});
test('expired emergency records cannot be used during an outage',async()=>{
 const storage=new Map([['gateway.emergency.v1',JSON.stringify({url:'https://a.example/',expires:Date.now()-1})]]);
 const p=page(['A'],{A:{delay:1}},{},{storage,apiFailure:503});await p.click();
 assert.equal(p.selected,undefined);assert.deepEqual(p.calls,[]);assert.equal(storage.has('gateway.emergency.v1'),false);
});
