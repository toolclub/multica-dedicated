import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen } from "@testing-library/react";
import { cloneElement, type ComponentProps, type ReactElement } from "react";
import { beforeEach, expect, it, vi } from "vitest";
import { updateWorkflowIntake, useWorkflowIntakeDraft } from "@multica/core/seeyon/workflows";
import { renderWithI18n } from "../../test/i18n";
import { useRequirementStart } from "./requirement-start";

vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign((selector: (s: { user: { id: string } }) => unknown) =>
    selector({ user: { id: "alice" } }), { getState: () => ({ user: { id: "alice" } }) }),
}));
vi.mock("../../projects/components/project-picker", () => ({
  ProjectPicker: ({ projectId, triggerRender, onUpdate }: {
    projectId: string | null;
    triggerRender: ReactElement<ComponentProps<"button">>;
    onUpdate: (update: { project_id: string }) => void;
  }) => cloneElement(triggerRender, { onClick: () => onUpdate({ project_id: "p" }) }, projectId || "No project"),
}));

function Intake({ onSend }: { onSend: (value: { project_id: string; version: string; module?: string }) => void }) {
  const requirement = useRequirementStart(true, "ws", "start");
  return <>
    {requirement.render(<button>Workflow</button>)}
    <textarea aria-label="Message" defaultValue="Deliver the address book" />
    <button onClick={() => {
      const value = requirement.validate();
      if (value) onSend({ project_id: requirement.fields.projectId, ...value });
    }}>Send</button>
  </>;
}

function mount() {
  const onSend = vi.fn();
  const client = new QueryClient();
  const view = renderWithI18n(<QueryClientProvider client={client}><Intake onSend={onSend} /></QueryClientProvider>);
  return { onSend, ...view };
}

beforeEach(() => useWorkflowIntakeDraft.getState().setDraft({ entries: {} }));

it("focuses required fields in order and can send with the optional module closed", () => {
  const { onSend } = mount();
  const send = screen.getByRole("button", { name: "Send" });
  const project = screen.getByRole("button", { name: "No project" });
  const version = screen.getByRole("textbox", { name: /Release version/ });
  expect(screen.getByTestId("requirement-module-toggle").parentElement).not.toHaveAttribute("open");
  fireEvent.click(send);
  expect(project).toHaveFocus();
  expect(project).toHaveAccessibleDescription("Choose a project.");
  fireEvent.click(project);
  fireEvent.click(send);
  expect(version).toHaveFocus();
  expect(version).toHaveAttribute("aria-invalid", "true");
  fireEvent.change(version, { target: { value: " V8.3 " } });
  fireEvent.click(send);
  expect(onSend).toHaveBeenCalledExactlyOnceWith({ project_id: "p", version: "V8.3" });
  expect(screen.getByRole("textbox", { name: "Message" })).toHaveValue("Deliver the address book");
});

it("reopens and focuses the saved invalid module and keeps a corrected value after reopening the draft", () => {
  updateWorkflowIntake("ws:alice:start", { projectId: "p", version: "V8.3", module: "one/two" });
  const view = mount();
  const toggle = screen.getByTestId("requirement-module-toggle");
  expect(toggle).toHaveTextContent("one/two");
  expect(toggle.parentElement).not.toHaveAttribute("open");
  fireEvent.click(screen.getByRole("button", { name: "Send" }));
  expect(view.onSend).not.toHaveBeenCalled();
  expect(toggle.parentElement).toHaveAttribute("open");
  const field = screen.getByRole("textbox", { name: "Module directory" });
  expect(field).toHaveFocus();
  expect(field).toHaveAccessibleDescription("Enter a module as a single directory name.");
  fireEvent.change(field, { target: { value: "通讯录" } });
  fireEvent.click(toggle);
  expect(toggle.parentElement).not.toHaveAttribute("open");
  expect(screen.queryByRole("alert")).toBeNull();
  view.unmount();
  const restored = mount();
  expect(screen.getByTestId("requirement-module-toggle")).toHaveTextContent("通讯录");
  fireEvent.click(screen.getByRole("button", { name: "Send" }));
  expect(restored.onSend).toHaveBeenCalledExactlyOnceWith({ project_id: "p", version: "V8.3", module: "通讯录" });
});
