import { expect, it } from "vitest";
import { screen } from "@testing-library/react";
import { ApiError } from "@multica/core/api";
import { renderWithI18n } from "../../test/i18n";
import { workflowFailure } from "@multica/core/seeyon/workflows";
import { useWorkflowCopy, problemText } from "./copy";
import { useWorkflowErrorMessage } from "./error-message";
import en from "../../locales/en/workflowOrchestration.json";
import zh from "../../locales/zh-Hans/workflowOrchestration.json";
import ja from "../../locales/ja/workflowOrchestration.json";
import ko from "../../locales/ko/workflowOrchestration.json";
import fr from "../../locales/fr/workflowOrchestration.json";
const messages={en,"zh-Hans":zh,ja,ko,fr};

it.each(["en","zh-Hans","ja","ko","fr"] as const)("localizes native workflow guard failures in %s", (locale) => {
  function Failure() {const message=useWorkflowErrorMessage();return <p>{message(new ApiError("workflow_acceptance_required",409,"",{code:"workflow_acceptance_required"}))}</p>;}
  renderWithI18n(<Failure />,{locale});
  expect(screen.getByText(messages[locale].execution.managedIssueHint)).toBeInTheDocument();
  expect(screen.queryByText("workflow_acceptance_required")).not.toBeInTheDocument();
});

it.each(["en","zh-Hans","ja","ko","fr"] as const)("gives specific recovery for permissions, missing parents and legacy references in %s",(locale)=>{
  function Failure(){const message=useWorkflowErrorMessage();return <>{["workflow_control_forbidden","workflow_parent_missing","workflow_legacy_reference_not_managed","workflow_rework_required","workflow_task_context_required","workflow_acceptance_stale"].map((code)=><p key={code}>{message(new ApiError(code,409,"",{code}))}</p>)}</>;}
  renderWithI18n(<Failure />,{locale});
  for(const key of ["controlForbidden","parentMissing","legacyReference","changedResult","runContextRequired","deliveryChanged"] as const) expect(screen.getByText(messages[locale].execution[key])).toBeInTheDocument();
});

it.each(["en","zh-Hans","ja","ko","fr"] as const)("uses the server problem code for an inaccessible selected assignee in %s",(locale)=>{
  const failure=workflowFailure(new ApiError("validation",422,"",{code:"workflow_incomplete",problems:[{node_id:"node",field:"assignee",code:"assignee_unavailable",message:"请选择负责人"}]}));
  function Problem(){const copy=useWorkflowCopy();const problem=failure.problems[0]!;return <p>{problemText(problem.field,copy,problem.code)}</p>;}
  renderWithI18n(<Problem/>,{locale});
  expect(screen.getByText(messages[locale].editor.missingActor)).toBeInTheDocument();
  expect(screen.queryByText(messages[locale].editor.requiredAssignee)).not.toBeInTheDocument();
  expect(screen.queryByText("请选择负责人")).not.toBeInTheDocument();
});

it.each(["en", "zh-Hans", "ja", "ko", "fr"] as const)("explains the manual-control boundary in %s", (locale) => {
  function Failure() {
    const message = useWorkflowErrorMessage();
    return <p>{message(new ApiError("Manual control", 409, "Conflict", { code: "workflow_released_node_affected" }))}</p>;
  }
  renderWithI18n(<Failure />, { locale });
  expect(screen.getByText(messages[locale].execution.releasedNodeAffected)).toBeInTheDocument();
  expect(screen.queryByText("workflow_released_node_affected")).not.toBeInTheDocument();
});

it.each(["en", "zh-Hans", "ja", "ko", "fr"] as const)("explains why an incomplete workflow's parent cannot be deleted in %s", (locale) => {
  function Failure() {
    const message = useWorkflowErrorMessage();
    return <p>{message(new ApiError("Incomplete execution", 409, "Conflict", { code: "workflow_parent_execution_incomplete" }))}</p>;
  }
  renderWithI18n(<Failure />, { locale });
  expect(screen.getByText(messages[locale].execution.parentExecutionIncomplete)).toBeInTheDocument();
  expect(screen.queryByText("workflow_parent_execution_incomplete")).not.toBeInTheDocument();
});

it.each(["en", "zh-Hans", "ja", "ko", "fr"] as const)("describes a pending automatic update in %s without showing its raw code", (locale) => {
  function Pending() {
    const message = useWorkflowErrorMessage();
    return <p>{message(new ApiError("pending", 409, "", { code: "workflow_plan_update_pending" }))}</p>;
  }
  renderWithI18n(<Pending />, { locale });
  expect(screen.getByText(messages[locale].execution.planUpdatePending)).toBeInTheDocument();
  expect(screen.queryByText("workflow_plan_update_pending")).not.toBeInTheDocument();
});
