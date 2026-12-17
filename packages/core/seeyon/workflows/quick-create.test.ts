// @vitest-environment node
import { beforeEach, expect, it, vi } from "vitest";
import { api, ApiClient, setApiInstance } from "../../api";
import { workflowApi } from "./api";
import { documentSchema } from "./schema";
import { ChatSessionSchema } from "../../api/schemas";
import { openWorkflowConversation, type PendingWorkflowConversation } from "./quick-create";
const reference = () => documentSchema.parse({id:"ref",workspace_id:"ws",kind:"reference",name:"Plan",version:1,active_revision:1,project_id:"project",graph:{nodes:[],edges:[]},created_at:"now",updated_at:"now"});
const session=ChatSessionSchema.parse({id:"session",agent_id:"mika",project_id:"project",status:"active"});
const input={userId:"member",attachment:{workflow_reference_id:"ref",workflow_revision:1},content:"Deliver this goal",attachmentIds:["file"],projectId:"project"};
beforeEach(()=>{vi.restoreAllMocks();setApiInstance(new ApiClient("http://example.test"));vi.spyOn(workflowApi,"get").mockResolvedValue(reference());vi.spyOn(ApiClient.prototype,"listMembers").mockResolvedValue([]);vi.spyOn(ApiClient.prototype,"listAgents").mockResolvedValue([{id:"mika",system_key:"mika",owner_id:"member",runtime_id:"runtime"}] as Awaited<ReturnType<typeof api.listAgents>>);vi.spyOn(ApiClient.prototype,"createChatSession").mockResolvedValue(session);vi.spyOn(ApiClient.prototype,"getChatSession").mockResolvedValue(session);vi.spyOn(ApiClient.prototype,"sendChatMessage").mockResolvedValue({message_id:"message",task_id:"task"} as Awaited<ReturnType<typeof api.sendChatMessage>>);});
it("uses a native project-bound Mika session and sends the workflow with the goal",async()=>{
 const result=await openWorkflowConversation(input,new Map());
 expect(ApiClient.prototype.createChatSession).toHaveBeenCalledWith({agent_id:"mika",title:"Plan",project_id:"project"},{workspaceId:"ws"});
 expect(ApiClient.prototype.sendChatMessage).toHaveBeenCalledWith("session","Deliver this goal",["file"],{...input.attachment,workspace:{workspaceId:"ws"}});
 expect(result.keepDraft).toBe(false);
});
it("reuses an empty session after a failed send",async()=>{
 const pending=new Map<string,PendingWorkflowConversation>();
 vi.mocked(ApiClient.prototype.sendChatMessage).mockRejectedValueOnce(new Error("offline"));
 await expect(openWorkflowConversation(input,pending)).rejects.toThrow("offline");
 await openWorkflowConversation(input,pending);
 expect(ApiClient.prototype.createChatSession).toHaveBeenCalledOnce();
 expect(ApiClient.prototype.sendChatMessage).toHaveBeenCalledTimes(2);
});
it("opens an already bound conversation after a lost response without resending",async()=>{
 vi.mocked(workflowApi.get).mockResolvedValue({...reference(),chatSessionId:"session"});
 const result=await openWorkflowConversation(input,new Map([["ref",{sessionId:session.id,projectId:"project",content:input.content}]]));
 expect(result.keepDraft).toBe(false);
 expect(ApiClient.prototype.createChatSession).not.toHaveBeenCalled();expect(ApiClient.prototype.sendChatMessage).not.toHaveBeenCalled();
});
it("preserves edited input when resuming an earlier accepted goal",async()=>{
 vi.mocked(workflowApi.get).mockResolvedValue({...reference(),chatSessionId:"session"});
 expect((await openWorkflowConversation({...input,content:"A changed goal"},new Map([["ref",{sessionId:session.id,projectId:"project",content:input.content}]]))).keepDraft).toBe(true);
 expect(ApiClient.prototype.sendChatMessage).not.toHaveBeenCalled();
});
it("refuses a conflicting project before creating or sending anything",async()=>{
 await expect(openWorkflowConversation({...input,projectId:"other"},new Map())).rejects.toThrow("workflow_project_mismatch");
 expect(ApiClient.prototype.createChatSession).not.toHaveBeenCalled();expect(ApiClient.prototype.sendChatMessage).not.toHaveBeenCalled();
});

it("prefers a usable local Mika and can start with the member's shared Mika when the local one is unavailable", async () => {
 const [mika] = await api.listAgents();
 if (!mika) throw new Error("Missing test fixture");
 const shared = {...mika, id: "shared", shared_by: "member"};
 const invoke = async (local: typeof mika) => {
   vi.mocked(ApiClient.prototype.listAgents).mockResolvedValue([{...shared, id: "other-share", shared_by: "another"}, shared, local]);
   await openWorkflowConversation(input, new Map());
   return vi.mocked(ApiClient.prototype.createChatSession).mock.lastCall?.[0].agent_id;
 };
 expect(await invoke(mika)).toBe("mika");
 expect(await invoke({...mika, runtime_id: ""})).toBe("shared");
 expect(await invoke({...mika, seeyon_share_status: "rejected"})).toBe("shared");
 expect(await invoke({...mika, owner_id: "another", permission_mode: "private"})).toBe("shared");
});
