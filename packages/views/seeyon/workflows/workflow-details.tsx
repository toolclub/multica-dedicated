import type { ComponentPropsWithoutRef, ReactNode } from "react";
import { ChevronRight, type IconComponent as LucideIcon } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";

type Props = ComponentPropsWithoutRef<"details"> & {
  icon: LucideIcon;
  label: ReactNode;
  preview?: ReactNode;
};

// Native disclosure keeps keyboard handling and the open state with the content.
export function WorkflowDetails({ icon: Icon, label, preview, className, children, ...props }: Props) {
  return (
    <details {...props} className={cn("group/step-detail min-w-0", className)}>
      <summary className="flex min-h-7 cursor-pointer list-none items-center gap-2 rounded-md text-label text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring group-open/step-detail:text-foreground [&::-webkit-details-marker]:hidden">
        <Icon aria-hidden="true" className="size-3.5 shrink-0" />
        <span className="min-w-0 [overflow-wrap:anywhere]">{label}</span>
        <ChevronRight aria-hidden="true" className="size-3.5 shrink-0 transition-transform group-open/step-detail:rotate-90 motion-reduce:transition-none" />
        {preview}
      </summary>
      <div className="min-w-0 pb-1 ps-5.5 text-label leading-5 [overflow-wrap:anywhere]">
        {children}
      </div>
    </details>
  );
}
