import http from "node:http"; import https from "node:https"; import fs from "node:fs";
const handler=(req,res)=>{let b="";req.on("data",d=>b+=d);req.on("end",()=>{
 console.log(req.method,req.url,req.headers.authorization??req.headers["x-api-key"]??"", b.slice(0,200));
 if(req.url.endsWith("/models")){res.setHeader("content-type","application/json");return res.end(JSON.stringify({object:"list",data:[{id:"company-large",object:"model"},{id:"company-small",object:"model"}]}));}
 if(req.url.includes("/chat/completions")){const j=JSON.parse(b);
  if(j.stream){res.setHeader("content-type","text/event-stream");const c=(d,f)=>res.write("data: "+JSON.stringify({id:"x",object:"chat.completion.chunk",created:1,model:j.model,choices:[{index:0,delta:d,finish_reason:f??null}]})+"\n\n");c({role:"assistant",content:"PONG from LiteLLM"});c({},"stop");res.write('data: {"id":"x","object":"chat.completion.chunk","created":1,"model":"'+j.model+'","choices":[],"usage":{"prompt_tokens":5,"completion_tokens":5,"total_tokens":10}}\n\n');res.end("data: [DONE]\n\n");}
  else{res.setHeader("content-type","application/json");res.end(JSON.stringify({id:"x",object:"chat.completion",created:1,model:j.model,choices:[{index:0,message:{role:"assistant",content:"PONG from LiteLLM"},finish_reason:"stop"}],usage:{prompt_tokens:5,completion_tokens:5,total_tokens:10}}));}
  return;}
 if(req.url.startsWith("/api/v4/user")){res.setHeader("content-type","application/json");res.statusCode=req.headers["private-token"]==="tok"?200:401;return res.end(JSON.stringify({username:"tester"}));}
 res.statusCode=404;res.end("{}");});};
const port=+process.argv[2]; const s=process.argv[3]?https.createServer({key:fs.readFileSync(process.argv[3]+"/key.pem"),cert:fs.readFileSync(process.argv[3]+"/chain.pem")},handler):http.createServer(handler); s.listen(port,"0.0.0.0");
