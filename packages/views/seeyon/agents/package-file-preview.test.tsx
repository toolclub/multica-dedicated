import { fireEvent, render, screen, cleanup } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import translations from "../../locales/en/agents.json";
import { PackageFilePreview } from "./package-file-preview";
vi.mock("../../i18n", () => ({ useT: () => ({ t: (selector: (r: typeof translations) => string) => selector(translations) }) }));
afterEach(cleanup);
const image = { path: "skills/example/diagram.png", encoding: "base64" as const, content: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a1ioAAAAASUVORK5CYII=", sha256: "sha" };
it("previews raster with bounded MIME and download, never editable base64", () => {
  render(<PackageFilePreview file={image} onChange={vi.fn()} />);
  expect(screen.getByRole("img")).toHaveAttribute("src", `data:image/png;base64,${image.content}`);
  expect(screen.getByRole("link", { name: "Download image" })).toHaveAttribute("download", "diagram.png");
  expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
  expect(screen.getByText(translations.plaza.image_review_notice)).toBeVisible();
});
it("does not render unsafe image sources", () => {
  render(<PackageFilePreview file={{ ...image, path: "diagram.svg" }} onChange={vi.fn()} />);
  expect(screen.queryByRole("img")).not.toBeInTheDocument();
  expect(screen.getByRole("alert")).toBeVisible();
});
it("keeps text files editable", () => {
  const onChange = vi.fn();
  render(<PackageFilePreview file={{ path: "skills/example/SKILL.md", content: "old", sha256: "sha" }} onChange={onChange} />);
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "new" } });
  expect(onChange).toHaveBeenCalledWith("new");
});
