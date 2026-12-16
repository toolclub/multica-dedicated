import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import en from "../../locales/en/agents.json";
import { ApplicationTaskWarnings } from "./task-warnings";

vi.mock("../../i18n", () => ({useT:()=>({t:(selector:(value:typeof en)=>string)=>selector(en)})}));
afterEach(cleanup);
it("shows omitted app and recovery reason without any model response",()=>{
 render(<ApplicationTaskWarnings items={[{type:"text",tool:"multica.app.unavailable",input:{warnings:[{plugin_id:"figma",code:"runtime_busy"}]}}]}/>);
 expect(screen.getByRole("status")).toHaveTextContent("Apps not enabled for this task");
 expect(screen.getByRole("status")).toHaveTextContent("figma");
 expect(screen.getByRole("status")).toHaveTextContent("This account is in use");
 expect(screen.getByRole("status")).toHaveTextContent("Apps panel");
});
it("adds no banner to unaffected tasks",()=>{render(<ApplicationTaskWarnings items={[]}/>);expect(screen.queryByRole("status")).toBeNull()});
