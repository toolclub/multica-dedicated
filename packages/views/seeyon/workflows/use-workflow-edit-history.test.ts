import { act, renderHook } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { useWorkflowEditHistory } from "./use-workflow-edit-history";

const blank = { name:"Blank", graph:{nodes:[],edges:[]}, dirty:false };

it("coalesces typing in one field and keeps other fields, non-text edits, pauses and branches distinct",()=>{
  const time=vi.spyOn(Date,"now").mockReturnValue(100);
  const {result}=renderHook(()=>useWorkflowEditHistory(()=>blank));
  try {
    act(()=>{
      result.current.edit({name:"One"},"name");
      result.current.edit({name:"One two"},"name");
      result.current.edit({projectId:"project"});
      result.current.edit({name:"Three"},"name");
    });
    time.mockReturnValue(2000);
    act(()=>result.current.edit({name:"Four"},"name"));
    act(()=>result.current.undo());
    expect(result.current.content.name).toBe("Three");
    act(()=>result.current.undo());
    expect(result.current.content).toMatchObject({name:"One two",projectId:"project"});
    act(()=>result.current.undo());
    expect(result.current.content.projectId).toBeUndefined();
    act(()=>result.current.undo());
    expect(result.current.content).toBe(blank);
    expect(result.current.canUndo).toBe(false);
    act(()=>result.current.redo());
    act(()=>result.current.edit({name:"New branch"},"name"));
    expect(result.current.canRedo).toBe(false);
    act(()=>result.current.undo());
    expect(result.current.content.name).toBe("One two");
  } finally {time.mockRestore();}
});

it("limits undo memory and starts a fresh baseline when an external document is loaded",()=>{
  const {result}=renderHook(()=>useWorkflowEditHistory(()=>blank));
  act(()=>{for(let i=1;i<=55;i++)result.current.edit({name:String(i)});});
  act(()=>{for(let i=0;i<55;i++)result.current.undo();});
  expect(result.current.content.name).toBe("5");
  expect(result.current.canUndo).toBe(false);
  expect(result.current.canRedo).toBe(true);
  act(()=>result.current.reset({...blank,name:"New revision"}));
  expect(result.current.canRedo||result.current.canUndo).toBe(false);
  expect(result.current.content.dirty).toBe(false);
});
