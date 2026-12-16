import "../../test/workflow-i18n";
import { expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
const state=vi.hoisted(()=>({push:vi.fn(),notice:vi.fn()}));
vi.mock("@multica/core/seeyon/workflows",()=>({useWorkflowConversation:()=>({mutateAsync:vi.fn()})}));
vi.mock("@multica/core/paths",()=>({useWorkspacePaths:()=>({chatSession:(id:string)=>`/ws/chat?session=${id}`})}));
vi.mock("../../navigation",()=>({useNavigation:()=>({push:state.push})}));
vi.mock("sonner",()=>({toast:{info:state.notice}}));
import { useWorkflowQuickCreate } from "./quick-create-handoff";
it("explains that newer unsent edits remain in the task draft when resuming an accepted request",()=>{
 function Harness(){const handoff=useWorkflowQuickCreate("ws");return <button onClick={()=>handoff.open("session",true)}>Continue</button>;}
 render(<Harness/>);fireEvent.click(screen.getByRole("button",{name:"Continue"}));
 expect(state.push).toHaveBeenCalledWith("/ws/chat?session=session");
 expect(state.notice).toHaveBeenCalledWith(expect.stringContaining("newer edits remain in the new-task draft"));
});
