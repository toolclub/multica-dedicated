import { Plug } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";

export function AppIcon({ icon, name, className }: { icon: string; name: string; className?: string }) {
  return <span className={cn("flex size-14 shrink-0 items-center justify-center rounded-2xl border border-surface-border bg-background", className)}>
    {icon === "figma" ? <svg viewBox="0 0 30 45" className="h-9 w-6" role="img" aria-label={name}>
      <path fill="#F24E1E" d="M7.5 0h7.5v15H7.5a7.5 7.5 0 010-15Z" />
      <path fill="#FF7262" d="M15 0h7.5a7.5 7.5 0 010 15H15Z" />
      <path fill="#A259FF" d="M7.5 15H15v15H7.5a7.5 7.5 0 010-15Z" />
      <circle fill="#1ABCFE" cx="22.5" cy="22.5" r="7.5" />
      <path fill="#0ACF83" d="M7.5 30H15v7.5a7.5 7.5 0 11-7.5-7.5Z" />
    </svg> : <Plug aria-hidden="true" className="size-6 text-muted-foreground" />}
  </span>;
}
