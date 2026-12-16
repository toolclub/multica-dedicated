import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { useExecutionCopy } from "./execution-copy";

export function TakeoverConfirmation({
  open,
  pending,
  allowed,
  onOpenChange,
  onConfirm,
}: {
  open: boolean;
  pending: boolean;
  allowed: boolean;
  onOpenChange: (open: boolean) => void;
  onConfirm: () => void;
}) {
  const copy = useExecutionCopy();
  return (
    <AlertDialog
      open={open}
      onOpenChange={(next) => {
        if (!pending) onOpenChange(next);
      }}
    >
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{copy.takeover}</AlertDialogTitle>
          <AlertDialogDescription>{copy.takeoverHint}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel disabled={pending}>
            {copy.cancel}
          </AlertDialogCancel>
          <AlertDialogAction disabled={pending || !allowed} onClick={onConfirm}>
            {copy.takeover}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}
