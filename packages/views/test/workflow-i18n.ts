import i18next from "i18next";
import { initReactI18next } from "react-i18next";
import workflowOrchestration from "../locales/en/workflowOrchestration.json";

void i18next.use(initReactI18next).init({
  lng:"en", fallbackLng:"en", initAsync:false,
  resources:{en:{workflowOrchestration}},
  interpolation:{escapeValue:false}, react:{useSuspense:false},
});

import { beforeEach } from "vitest";
import { setCurrentWorkspace } from "@multica/core/platform";
beforeEach(async () => {
  localStorage.clear();
  setCurrentWorkspace("workflow-test", "ws");
  await Promise.resolve();
});
