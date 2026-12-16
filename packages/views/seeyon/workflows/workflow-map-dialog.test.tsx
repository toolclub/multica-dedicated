import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { useState } from "react";
import { expect, it } from "vitest";
import { WorkflowMapDialog } from "./workflow-map-dialog";

function StatefulSurface({ expanded, toggle }: { expanded: boolean; toggle: () => void }) {
  const [note, setNote] = useState("");
  return <>
    <button data-workflow-expand onClick={toggle}>{expanded ? "Restore" : "Enlarge"}</button>
    <input aria-label="Draft" value={note} onChange={e=>setNote(e.target.value)}/>
  </>;
}

it("promotes one live form into a dialog and restores its input, focus and inline scroll on Escape", async()=>{
  render(<div data-testid="reader"><WorkflowMapDialog title="Workflow graph" closeLabel="Close">
    {(expanded,toggle)=><StatefulSurface expanded={expanded} toggle={toggle}/>}
  </WorkflowMapDialog></div>);
  const reader=screen.getByTestId("reader");
  Object.defineProperties(reader,{scrollHeight:{value:900},clientHeight:{value:350}});
  reader.scrollTop=132;
  const input=screen.getByRole("textbox",{name:"Draft"});
  const opener=screen.getByRole("button",{name:"Enlarge"});
  fireEvent.change(input,{target:{value:"Check the department selector"}});
  opener.focus();
  fireEvent.click(opener);
  const dialog=await screen.findByRole("dialog",{name:"Workflow graph"});
  expect(within(dialog).getByRole("textbox")).toBe(input);
  expect(reader.contains(input)).toBe(false);
  fireEvent.change(input,{target:{value:"Check departments and subsidiaries"}});
  reader.scrollTop=0;
  fireEvent.keyDown(within(dialog).getByRole("button",{name:"Restore"}),{key:"Escape",code:"Escape"});
  await waitFor(()=>expect(screen.queryByRole("dialog")).toBeNull());
  expect(reader.contains(input)).toBe(true);
  expect(screen.getByRole("textbox")).toHaveValue("Check departments and subsidiaries");
  expect(reader.scrollTop).toBe(132);
  await waitFor(()=>expect(opener).toHaveFocus());
});
