import { execFileSync } from "node:child_process";
import { mkdir, writeFile, copyFile } from "node:fs/promises";
import { homedir } from "node:os";
import { resolve, join } from "node:path";
import { TestApiClient } from "../fixtures";

type Workspace = { id:string;slug:string };
export type RecoveryActor = {api:TestApiClient;user:{id:string;email:string;name:string};role:string};
export async function recoveryRequest(api:TestApiClient,path:string,method="GET",body?:unknown,headers?:Record<string,string>) {
  const response=await api.request(path,{method,headers,...(body===undefined?{}:{body:JSON.stringify(body)})});
  if(!response.ok)throw new Error(`${method} ${path}: ${response.status} ${await response.text()}`);
  const text=await response.text();return text?JSON.parse(text):null;
}
const docker=(...args:string[])=>execFileSync("docker",args,{encoding:"utf8",timeout:30_000}).trim();
const inspect=(name:string)=>JSON.parse(docker("inspect",name))[0];
const scope=(api:TestApiClient,workspace:Workspace)=>{api.setWorkspaceId(workspace.id);api.setWorkspaceSlug(workspace.slug);};
async function until<T>(label:string,read:()=>Promise<T|undefined|false>):Promise<T>{
  const deadline=Date.now()+60_000;
  while(Date.now()<deadline){const value=await read();if(value)return value;await new Promise(resolve=>setTimeout(resolve,250));}
  throw new Error(`Timed out: ${label}`);
}

/** Every mutation is scoped to new fixture workspaces and its own daemon. */
export async function createRecoveryEnvironment(suffix:string) {
  if(process.env.MULTICA_NODE_COLLAB_RECOVERY_SMOKE!=="1")throw new Error("Enable the isolated recovery fixture explicitly");
  const project="multica-workflow-confirmation-20261110";
  const backend=inspect(`${project}-backend-1`);
  if(backend.Config.Labels["com.docker.compose.project"]!==project)throw new Error("Unexpected Docker project");
  if(!backend.Config.Env.includes("LDAP_URL=ldap://ldap:389"))throw new Error("Backend does not use the simulated LDAP directory");
  const endpoint=new URL(process.env.NEXT_PUBLIC_API_URL!);
  if(!["localhost","127.0.0.1"].includes(endpoint.hostname)||!backend.NetworkSettings.Ports["8080/tcp"].some((p:{HostIp:string;HostPort:string})=>["127.0.0.1","::1"].includes(p.HostIp)&&p.HostPort===endpoint.port))throw new Error("API does not match the isolated backend binding");
  const network=Object.keys(backend.NetworkSettings.Networks).find(name=>name.startsWith(`${project}_`));
  if(!network)throw new Error("Isolated network missing");
  const ldapName=`${project}-ldap-1`;
  const ldap=inspect(ldapName);
  if(ldap.Config.Labels["com.docker.compose.project"]!==project || !ldap.Config.Env.includes("LDAP_DOMAIN=workflow.test"))throw new Error("Not the simulated LDAP directory");
  const identity=`recovery-${suffix}`;
  const addUser=(username:string)=>{
    const ldif=[`dn: uid=${username},ou=people,dc=workflow,dc=test`,`objectClass: inetOrgPerson`,`cn: Recovery ${username}`,`sn: Recovery`,`uid: ${username}`,`mail: ${username}@workflow.test`,`employeeType: active`,`userPassword: ${username}`,""].join("\n");
    execFileSync("docker",["exec","-i",ldapName,"ldapadd","-x","-H","ldap://127.0.0.1:389","-D","cn=admin,dc=workflow,dc=test","-w","admin"],{input:ldif,encoding:"utf8",timeout:15_000});
  };
  addUser(identity);
  const publisherApi=new TestApiClient();const owner=await publisherApi.loginLDAP(identity,identity,{waitForRateLimit:true});
  const publisher:Workspace=await recoveryRequest(publisherApi,"/api/workspaces","POST",{name:`Recovery publisher ${suffix}`,slug:`recovery-publisher-${suffix}`});
  const consumer:Workspace=await recoveryRequest(publisherApi,"/api/workspaces","POST",{name:`Recovery consumer ${suffix}`,slug:`recovery-consumer-${suffix}`});
  scope(publisherApi,publisher);
  const consumerApi=publisherApi.forkForWorkspace(consumer.id,consumer.slug);
  await recoveryRequest(consumerApi,"/api/seeyon/workflows/config","PATCH",{enabled:true});
  const actors:Record<string,RecoveryActor>={owner:{api:consumerApi,user:owner.user,role:"owner"}};
  for(const username of ["alice","bob"]){
    const unique=`${identity}-${username}`;addUser(unique);
    const api=new TestApiClient();const login=await api.loginLDAP(unique,unique,{waitForRateLimit:true});
    const invitation=await recoveryRequest(consumerApi,`/api/workspaces/${consumer.id}/members`,"POST",{email:login.user.email,role:"member"});
    await recoveryRequest(api,`/api/invitations/${invitation.id}/accept`,"POST",{});scope(api,consumer);
    actors[username]={api,user:login.user,role:"member"};
  }
  const directory=join(homedir(),".multica/dev/deployments/workflow-recovery-20261112",identity,"runtime");
  for(const part of ["bin","home/.multica","workspaces"])await mkdir(join(directory,part),{recursive:true,mode:0o700});
  await writeFile(join(directory,"home/.multica/config.json"),JSON.stringify({server_url:"http://backend:8080",workspace_id:publisher.id,token:publisherApi.getToken()}),{mode:0o600});
  await copyFile(resolve("server/internal/seeyon/workflows/verification/collaboration/worker.py"),join(directory,"bin/worker.py"));
  await writeFile(join(directory,"bin/claude"),'#!/bin/sh\nexec python3 /fixture/bin/worker.py "$@"\n',{mode:0o700});
  await writeFile(join(directory,".controlled-node-collaboration"),"");
  const modes:Record<string,unknown>={};
  const setMode=async(agentId:string,mode:unknown)=>{modes[agentId]=mode;await writeFile(join(directory,"collaboration-scenario.json"),JSON.stringify({agents:modes}));};
  const container=`multica-workflow-recovery-${suffix}`;
  const daemonId=`workflow-recovery-${suffix}`;
  const image=process.env.MULTICA_RECOVERY_RUNTIME_IMAGE??"multica-workflow-confirmation-runtime:local";
  docker("run","-d","--name",container,"--label",`com.seeyon.workflow-recovery=${identity}`,"--network",network,"-v",`${directory}:/fixture`,"-e","HOME=/fixture/home","-e","PATH=/fixture/bin:/app:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin","-e",`MULTICA_DAEMON_ID=${daemonId}`,"-e","MULTICA_GC_ENABLED=false","-e","IS_SANDBOX=1","--entrypoint","/app/multica",image,"daemon","start","--foreground","--server-url","http://backend:8080","--workspaces-root","/fixture/workspaces","--poll-interval","1s","--heartbeat-interval","2s","--max-concurrent-tasks","2","--no-auto-update","--no-auto-reload");
  const assertContainer=()=>{const data=inspect(container);if(data.Config.Labels["com.seeyon.workflow-recovery"]!==identity)throw new Error("Not this fixture's runtime");return data;};
  let runtime:any;
  try {
    runtime=await until<any>("dedicated runtime registration",async()=>{const rows=await recoveryRequest(publisherApi,"/api/runtimes");return rows.find((r:any)=>r.daemon_id===daemonId&&r.provider==="claude");});
    await recoveryRequest(publisherApi,`/api/runtimes/${runtime.id}`,"PATCH",{custom_name:`Recovery machine ${suffix}`});
  } catch(error) {
    if(assertContainer().State.Running)docker("stop","--time","5",container);
    throw error;
  }
  return {
    publisher,consumer,publisherApi,actors,runtime,container,directory,setMode,
    async agent(name:string,mode:unknown={action:"discuss"},customEnv?:Record<string,string>){
      const agent=await recoveryRequest(publisherApi,"/api/agents","POST",{name:`${identity} ${name}`,runtime_id:runtime.id,visibility:"workspace",instructions:"Controlled local fixture; no model, no business code.",...(customEnv?{custom_env:customEnv}:{})});
      await setMode(agent.id,mode);
      await recoveryRequest(publisherApi,`/api/agents/${agent.id}/shares`,"POST",{workspace_id:consumer.id});
      return agent;
    },
    pause(){assertContainer();docker("pause",container);},
    stopWithoutReceipt(){
      const data=assertContainer();
      if(data.NetworkSettings.Networks[network])docker("network","disconnect",network,container);
      if(data.State.Paused)docker("unpause",container);
      if(inspect(container).State.Running)docker("kill","--signal=KILL",container);
      if(inspect(container).State.Running)throw new Error("Old runtime process is still running");
    },
    start(){const data=assertContainer();if(!data.NetworkSettings.Networks[network])docker("network","connect",network,container);docker("start",container);},
    async cleanup(){
      const data=assertContainer();
      if(data.State.Paused)docker("unpause",container);
      if(inspect(container).State.Running)docker("stop","--time","5",container);
      await writeFile(join(directory,"runtime-log.txt"),docker("logs","--tail","150",container));
    },
  };
}
