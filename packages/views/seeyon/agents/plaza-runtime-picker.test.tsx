// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import type { RuntimeDevice } from "@multica/core/types";
import enCommon from "../../locales/en/common.json";
import enAgents from "../../locales/en/agents.json";
import enIssues from "../../locales/en/issues.json";
import { PlazaRuntimePicker } from "./plaza-runtime-picker";

vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("../../runtimes/components/provider-logo", () => ({ ProviderLogo: () => null }));

function runtime(id: string, alias?: string): RuntimeDevice {
  return {
    id, workspace_id: "ws", daemon_id: `daemon-${id}`, name: `Pi (${id}.local)`,
    provider: "pi", runtime_mode: "local", owner_id: "me", status: "online",
    visibility: "private", custom_name: alias, metadata: {},
    last_seen_at: new Date().toISOString(), created_at: "", updated_at: "",
    device_info: `${id}.local · Linux (amd64)`, launch_header: "",
  } as RuntimeDevice;
}

function mount(runtimes: RuntimeDevice[], installation = true) {
  const onSelect = vi.fn();
  const result = render(
    <I18nProvider locale="en" resources={{ en: { common: enCommon, agents: enAgents, issues: enIssues } }}>
      <PlazaRuntimePicker installation={installation} runtimes={runtimes} members={[]}
        currentUserId="me" selectedRuntimeId={runtimes[0]?.id ?? ""} onSelect={onSelect} />
    </I18nProvider>,
  );
  const trigger = result.container.querySelector<HTMLButtonElement>('[data-slot="popover-trigger"]')!;
  return { trigger, onSelect };
}

afterEach(cleanup);
describe("Plaza installation location", () => {
  it("uses the native machine alias and keeps provider visible without mutating runtimes", () => {
    const item = runtime("box", "Build machine");
    const original = { ...item };
    const { trigger } = mount([item]);
    expect(screen.getByText("Install location (machine / runtime)")).toBeInTheDocument();
    expect(trigger).toHaveTextContent("Build machine");
    expect(trigger).toHaveTextContent("Pi");
    expect(item).toEqual(original);
  });

  it("falls back to the machine hostname when no alias exists", () => {
    const { trigger } = mount([runtime("server")]);
    expect(trigger).toHaveTextContent("server.local");
    expect(trigger).toHaveTextContent("Pi");
  });

  it("leaves the official picker display unchanged for publishing", () => {
    const { trigger } = mount([runtime("server")], false);
    expect(screen.queryByText("Install location (machine / runtime)")).not.toBeInTheDocument();
    expect(trigger).toHaveTextContent("Pi (server.local)");
  });

  it("reuses native search to select the intended runtime among 100 machines", () => {
    const { trigger, onSelect } = mount(Array.from({ length: 100 }, (_, i) => runtime(`server-${i}`, `Machine ${i}`)));
    fireEvent.click(trigger);
    fireEvent.change(screen.getByPlaceholderText(/Search/i), { target: { value: "Machine 99" } });
    expect(screen.getByText("Machine 99")).toBeInTheDocument();
    expect(screen.queryByText("Machine 50")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /Pi.*server-99/i }));
    expect(onSelect).toHaveBeenCalledWith("server-99");
  });
});
