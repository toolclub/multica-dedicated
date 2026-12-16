"use client";

import { useCallback, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { X } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogClose, DialogContent, DialogHeader, DialogTitle } from "@multica/ui/components/ui/dialog";

type ScrollOffset = { element: HTMLElement; top: number; left: number };

// Keep the same React Flow, input elements and node-local drafts alive while
// moving the canvas between its inline slot and the shared accessible dialog.
export function WorkflowMapDialog({ title, closeLabel, children }: {
  title: string;
  closeLabel: string;
  children: (expanded: boolean, toggle: () => void) => ReactNode;
}) {
  const inline = useRef<HTMLDivElement>(null);
  const [surface, setSurface] = useState<HTMLDivElement | null>(null);
  const [open, setOpen] = useState(false);
  const returnFocus = useRef<HTMLButtonElement | null>(null);
  const offsets = useRef<ScrollOffset[]>([]);
  const enlarged = useRef(false);

  useLayoutEffect(() => {
    const host = document.createElement("div");
    inline.current?.append(host);
    setSurface(host);
    return () => host.remove();
  }, []);

  const attachToDialog = useCallback((element: HTMLDivElement | null) => {
    if (element && surface && enlarged.current) element.append(surface);
  }, [surface]);

  const restore = useCallback(() => {
    for (const { element, top, left } of offsets.current) {
      if (element.isConnected) { element.scrollTop = top; element.scrollLeft = left; }
    }
  }, []);

  useLayoutEffect(() => {
    if (open || !surface || !inline.current || surface.parentElement === inline.current) return;
    inline.current.append(surface);
    inline.current.style.height = "";
    restore();
    const frame = requestAnimationFrame(restore);
    return () => cancelAnimationFrame(frame);
  }, [open, surface, restore]);

  function change(next: boolean) {
    if (next === enlarged.current) return;
    const slot = inline.current;
    if (next && slot) {
      returnFocus.current = slot.querySelector("[data-workflow-expand]");
      offsets.current = [];
      for (let el: HTMLElement | null = slot.parentElement; el; el = el.parentElement) {
        if (el.scrollHeight > el.clientHeight || el.scrollWidth > el.clientWidth)
          offsets.current.push({ element: el, top: el.scrollTop, left: el.scrollLeft });
      }
      slot.style.height = slot.getBoundingClientRect().height + "px";
    }
    enlarged.current = next;
    setOpen(next);
  }

  return <>
    <div ref={inline} />
    <Dialog open={open} onOpenChange={change}>
      {surface && createPortal(children(open, () => change(!enlarged.current)), surface)}
      <DialogContent data-testid="workflow-map-dialog" showCloseButton={false}
        initialFocus={() => returnFocus.current}
        finalFocus={() => returnFocus.current}
        className="flex !h-[94%] !w-[98%] !max-w-[112rem] flex-col gap-0 overflow-hidden p-0">
        <DialogHeader className="flex shrink-0 flex-row items-center justify-between border-b border-surface-border px-4 py-2">
          <DialogTitle>{title}</DialogTitle>
          <DialogClose render={<Button variant="ghost" size="icon-sm" aria-label={closeLabel} />}><X className="size-4" /></DialogClose>
        </DialogHeader>
        <div ref={attachToDialog} className="min-h-0 flex-1 overflow-auto" />
      </DialogContent>
    </Dialog>
  </>;
}
