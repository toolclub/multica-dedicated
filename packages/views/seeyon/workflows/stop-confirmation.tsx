import type { WorkflowWaitingRun } from "@multica/core/seeyon/workflows";
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent,
  AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { useExecutionCopy } from "./execution-copy";

export function StopConfirmation({run,pending,allowed,error,onClose,onConfirm}:{
  run?:WorkflowWaitingRun;pending:boolean;allowed:boolean;error?:string;
  onClose:()=>void;onConfirm:()=>void;
}) {
  const c=useExecutionCopy();
  return <AlertDialog open={!!run} onOpenChange={open=>{if(!open && !pending)onClose();}}>
    <AlertDialogContent>
      <AlertDialogHeader>
        <AlertDialogTitle>{c.confirmStoppedTitle}</AlertDialogTitle>
        <AlertDialogDescription>{c.confirmStoppedHint}</AlertDialogDescription>
      </AlertDialogHeader>
      {run && <div className="space-y-1 text-caption"><p>{[run.agentName,run.runtimeLabel,run.issueIdentifier].filter(Boolean).join(" · ")}</p><p title={run.taskId} className="text-muted-foreground">{c.waitingRun} {run.taskId.slice(-8)}</p></div>}
      {error && <p role="alert" className="text-caption text-destructive">{error}</p>}
      <AlertDialogFooter>
        <AlertDialogCancel disabled={pending}>{c.cancel}</AlertDialogCancel>
        <AlertDialogAction disabled={pending || !allowed} aria-busy={pending} onClick={onConfirm}>{c.confirmStopped}</AlertDialogAction>
      </AlertDialogFooter>
    </AlertDialogContent>
  </AlertDialog>;
}
