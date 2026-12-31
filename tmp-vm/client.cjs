const {execFileSync}=require("child_process");const os=require("os");const fs=require("fs");
const {chromium}=require(process.cwd()+"/node_modules/@playwright/test");
const ao=(...a)=>execFileSync(process.env.SERVER_AO,a,{encoding:"utf8",env:{...process.env,AO_DATA_DIR:process.env.SERVER_DATA,AO_RUN_FILE:process.env.SERVER_RUN}});
const ip=Object.values(os.networkInterfaces()).flat().find(i=>i.family==="IPv4"&&!i.internal).address;
const sleep=t=>new Promise(r=>setTimeout(r,t));
let n=0;
(async()=>{
 let b;for(let i=0;i<90&&!b;i++){b=await chromium.connectOverCDP("http://127.0.0.1:9333").catch(()=>null);if(!b)await sleep(2000)}
 let p;for(let i=0;i<60&&!p;i++){p=b.contexts()[0].pages().find(p=>p.url().includes("5173"));if(!p)await sleep(1000)}
 const shot=async()=>{const b=await p.screenshot({type:"jpeg",quality:45});n++;console.log(`IMG${n} `+b.toString("base64"));console.log(`-- ${n}`,(await p.locator("body").innerText()).slice(0,500).replace(/\n+/g," | "))};
 p.setDefaultTimeout(8000);await sleep(8000);await shot();
 for(let i=0;i<5;i++){const c=p.getByRole("button",{name:/^(Continue|Skip|Get started|Done|Finish|Start|Not now)/}).last();if(!await c.count())break;await c.click().catch(()=>{});await sleep(1500)}
 const code=/code: (\S+)/.exec(ao("remote","pair"))[1];const url=`http://${ip}:3011`;console.log("pairing with",url);
 console.log("ADD",JSON.stringify(await p.evaluate(async([url,code])=>{try{return await window.ao.remotes.add({label:"Company VM",url,password:code})}catch(e){return "FAILED "+e}},[url,code])));
 console.log(ao("remote","devices"));
 const host=await p.evaluate(async url=>{try{return await window.ao.remotes.connect(url)}catch(e){return "FAILED "+e}},url);console.log("CONNECT",JSON.stringify(host));
 await p.reload();await sleep(9000);
 for(let i=0;i<3;i++){const c=p.getByRole("button",{name:/^(Not now|Skip|Continue)/}).last();if(!await c.count())break;await c.click().catch(()=>{});await sleep(1500)}
 await shot();
 await p.getByText("vm-check",{exact:true}).first().click();await sleep(6000);await shot();
 const box=p.locator("[contenteditable=true],textarea").last();await box.click();await p.keyboard.type("second message from my own computer");await p.keyboard.press("Enter");await sleep(12000);await shot();
 const text=await p.locator("body").innerText();
 console.log("RESULT replies seen in the client:",(text.match(/PONG from LiteLLM/g)||[]).length,"own message seen:",text.includes("second message from my own computer"));
 await b.close();
})().catch(e=>{console.error(e);process.exit(1)});
