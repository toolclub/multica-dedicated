import {
  fireEvent,
  render,
  screen,
  waitFor,
  cleanup,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { beforeEach, afterEach, describe, it, expect, vi } from "vitest";
import translations from "../../locales/en/agents.json";
vi.mock("../../i18n", () => ({
  useT: () => ({
    t: (selector: (value: typeof translations) => string) =>
      selector(translations),
  }),
}));
import {
  plazaApi,
  type PlazaBootstrapVersion,
} from "@multica/core/seeyon/agents";
import { BootstrapManager } from "./bootstrap-manager";
const version: PlazaBootstrapVersion = {
  id: "v1",
  version: "2026.09.28.1",
  sha256: "abc",
  sourceCommit: "",
  createdAt: "",
  createdBy: "owner",
  isDefault: true,
  source: "uploaded",
};
let client: QueryClient;
beforeEach(() => {
  client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  vi.spyOn(plazaApi, "bootstrapVersions").mockResolvedValue({
    canManage: false,
    defaultVersionId: "v1",
    versions: [version],
  });
  vi.spyOn(plazaApi, "bootstrapEvents").mockResolvedValue({ items: [] });
});
afterEach(() => {
  cleanup();
  client.clear();
  vi.restoreAllMocks();
});
function page() {
  const result = render(
    <QueryClientProvider client={client}>
      <BootstrapManager wsId="w" userId="u" />
    </QueryClientProvider>,
  );
  fireEvent.click(screen.getByText("Plaza assembly skill"));
  return result;
}
describe("workspace baseline permissions", () => {
  it("lets members view the default without upload or activation controls", async () => {
    page();
    await screen.findByText("2026.09.28.1");
    expect(
      screen.queryByRole("button", { name: "Upload version" }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: "Use as default / rollback" }),
    ).not.toBeInTheDocument();
    expect(plazaApi.bootstrapEvents).not.toHaveBeenCalled();
  });
  it("allows authorized administrators to explicitly activate an older default", async () => {
    vi.mocked(plazaApi.bootstrapVersions).mockResolvedValue({
      canManage: true,
      defaultVersionId: "v1",
      versions: [
        version,
        { ...version, id: "old", version: "2026.09.20.3", isDefault: false },
      ],
    });
    const activate = vi
      .spyOn(plazaApi, "activateBootstrap")
      .mockResolvedValue({ version });
    page();
    fireEvent.click(
      await screen.findByRole("button", { name: "Use as default / rollback" }),
    );
    await waitFor(() => expect(activate).toHaveBeenCalledWith("w", "old"));
    expect(plazaApi.bootstrapEvents).toHaveBeenCalledWith("w");
    await screen.findByText(translations.plaza.baseline.activated);
  });
  it("uploads the reviewed archive without mutating the default automatically", async () => {
    vi.mocked(plazaApi.bootstrapVersions).mockResolvedValue({
      canManage: true,
      defaultVersionId: "v1",
      versions: [version],
    });
    const upload = vi
      .spyOn(plazaApi, "uploadBootstrap")
      .mockResolvedValue({ version });
    const activate = vi.spyOn(plazaApi, "activateBootstrap");
    page();
    const input = await screen.findByLabelText(
      "Reviewed workspace-compose.skill",
    );
    const file = new File(["zip fixture"], "workspace-compose.skill", {
      type: "application/octet-stream",
    });
    fireEvent.change(input, { target: { files: [file] } });
    fireEvent.click(screen.getByRole("button", { name: "Upload version" }));
    await waitFor(() => expect(upload).toHaveBeenCalledWith("w", file, ""));
    expect(activate).not.toHaveBeenCalled();
    await screen.findByText(translations.plaza.baseline.uploaded);
    expect(input).toHaveValue("");
  });
});
