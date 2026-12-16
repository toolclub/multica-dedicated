import { Loader2 } from "@multica/ui/icons";

export function AuthorizationProgress({ message }: { message: string }) {
  return <div role="status" className="mt-4 flex items-center gap-3.5 rounded-xl border border-primary/15 bg-primary/5 px-4 py-3.5 motion-safe:animate-in motion-safe:fade-in motion-safe:slide-in-from-bottom-1">
    <span aria-hidden="true" className="relative flex size-9 shrink-0 items-center justify-center rounded-full bg-primary/10 text-primary">
      <span className="absolute inset-0 rounded-full bg-primary/15 motion-safe:animate-ping motion-reduce:animate-none" />
      <Loader2 className="relative size-4 motion-safe:animate-spin motion-reduce:animate-none" />
    </span>
    <span className="text-caption font-medium text-foreground">{message}</span>
  </div>;
}
