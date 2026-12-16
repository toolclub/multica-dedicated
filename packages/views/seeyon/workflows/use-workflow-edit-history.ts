import { useCallback, useReducer } from "react";
import type { KeyboardEvent } from "react";
import type { WorkflowEditorDraft } from "@multica/core/seeyon/workflows";

type Content = Pick<WorkflowEditorDraft, "name" | "graph" | "dirty" | "templateId" | "templateRevision" | "projectId">;
type History = { present:Content; past:Content[]; future:Content[]; group?:string; lastEdit?:number };
type Action =
  | { type:"edit"; patch:Partial<Content>; group?:string; at:number }
  | { type:"reset"; content:Content }
  | { type:"undo" | "redo" };

const initialHistory = (present: Content): History => ({present, past:[], future:[]});
const limit = 50;
const typingPauseMs = 750;

function reduceHistory(state: History, action: Action): History {
  switch (action.type) {
    case "reset": return initialHistory(action.content);
    case "undo": {
      const previous = state.past.at(-1);
      return previous ? { present:previous, past:state.past.slice(0,-1), future:[state.present,...state.future] } : state;
    }
    case "redo": {
      const [next,...future] = state.future;
      return next ? { present:next, past:[...state.past,state.present], future } : state;
    }
    case "edit": {
      const patch = action.patch;
      const keys = Object.keys(patch) as (keyof Content)[];
      if (keys.every(key=>state.present[key] === patch[key])) return state;
      const coalesce = action.group !== undefined && action.group === state.group &&
        state.lastEdit !== undefined && action.at - state.lastEdit < typingPauseMs;
      return { present:{...state.present, dirty:true, ...patch}, past:coalesce ? state.past : [...state.past.slice(1-limit), state.present],
        future:[], group:action.group, lastEdit:action.at };
    }
  }
}

export function useWorkflowEditHistory(initialize:() => Content) {
  const [state,dispatch]=useReducer(reduceHistory,initialize,get=>initialHistory(get()));
  const edit=useCallback((patch:Partial<Content>,group?:string)=>dispatch({type:"edit",patch,group,at:Date.now()}),[]);
  const reset=useCallback((content:Content)=>dispatch({type:"reset",content}),[]);
  const undo=useCallback(()=>dispatch({type:"undo"}),[]);
  const redo=useCallback(()=>dispatch({type:"redo"}),[]);
  return {content:state.present,edit,reset,undo,redo,canUndo:state.past.length>0,canRedo:state.future.length>0};
}

export type CanvasHistoryControls = Pick<ReturnType<typeof useWorkflowEditHistory>,"undo"|"redo"|"canUndo"|"canRedo">;

export function handleWorkflowHistoryKey(event:KeyboardEvent<HTMLElement>,history:CanvasHistoryControls) {
  if (event.defaultPrevented || event.nativeEvent.isComposing || event.altKey || !(event.metaKey || event.ctrlKey)) return;
  if (!(event.target instanceof HTMLElement) || !event.currentTarget.contains(event.target) ||
    event.target.closest("input, textarea, select, [contenteditable]:not([contenteditable=false]), [role=textbox]")) return;
  const key=event.key.toLowerCase();
  if (!(key === "z" || (key === "y" && !event.shiftKey))) return;
  const redo=key === "y" || event.shiftKey;
  if (redo ? !history.canRedo : !history.canUndo) return;
  event.preventDefault();
  event.stopPropagation();
  if (redo) history.redo(); else history.undo();
}
