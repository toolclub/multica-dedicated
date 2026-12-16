"use client";
import { useWorkflowConversation, type WorkflowAttachment } from "@multica/core/seeyon/workflows";
import { useWorkspacePaths } from "@multica/core/paths";
import { useNavigation } from "../../navigation";
import { useWorkflowCopy } from "./copy";
import { toast } from "sonner";

export function useWorkflowQuickCreate(wsId: string) {
  const mutation=useWorkflowConversation(wsId);
  const paths=useWorkspacePaths();
  const navigation=useNavigation();
  const c=useWorkflowCopy();
  return {
    label:c.startWorkflowChat,
    open:(id:string,keepDraft=false)=>{
      navigation.push(paths.chatSession(id));
      if(keepDraft) toast.info(c.workflowDraftRetained);
    },
    send:async(input:{attachment:WorkflowAttachment;content:string;attachmentIds?:string[];projectId?:string|null;priority?:string;dueDate?:string|null;parentIssueId?:string;parentIssueIdentifier?:string})=>{
      const notes=[
        input.priority && input.priority!=="none" ? `${c.requestPriority}: ${input.priority}` : "",
        input.dueDate ? `${c.requestDueDate}: ${input.dueDate}` : "",
        input.parentIssueId ? `${c.requestParent}: [${input.parentIssueIdentifier || c.openParentIssue}](mention://issue/${input.parentIssueId})` : "",
      ].filter(Boolean);
      try {
        return await mutation.mutateAsync({...input,content:[input.content,...notes].join("\n\n")});
      } catch(error) {
        if(error instanceof Error) {
          if(error.message==="workflow_coordinator_required") throw new Error(c.mikaRequired);
          if(error.message==="workflow_project_mismatch") throw new Error(c.projectMismatch);
          if(error.message==="workflow_plan_changed") throw new Error(c.proposalChanged);
        }
        throw error;
      }
    },
  };
}
