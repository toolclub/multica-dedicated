// @vitest-environment node
import { describe, expect, it } from "vitest";
import { originSourceUrl, originVersion, type OriginInfo } from "./origin";

// `origin` is persisted JSONB writable verbatim through the skill update API,
// so originSourceUrl is the only thing standing between a hand-edited
// source_url and a live href. These tests pin the fail-closed behaviour.
describe("originSourceUrl", () => {
  const github = (source_url?: string): OriginInfo => ({
    type: "github",
    source_url,
  });

  it("accepts a source_url on the declared origin's own host", () => {
    const url = "https://github.com/anthropics/skills/tree/main/animations";
    expect(originSourceUrl(github(url))).toBe(url);
    expect(
      originSourceUrl({ type: "skills_sh", source_url: "https://skills.sh/a/b/c" }),
    ).toBe("https://skills.sh/a/b/c");
    expect(
      originSourceUrl({ type: "clawhub", source_url: "https://clawhub.ai/owner/slug" }),
    ).toBe("https://clawhub.ai/owner/slug");
  });

  it("accepts http and www variants, matching the server allowlist", () => {
    expect(originSourceUrl(github("http://www.github.com/a/b"))).toBe(
      "http://www.github.com/a/b",
    );
    expect(originSourceUrl(github("https://WWW.GITHUB.COM/a/b"))).toBe(
      "https://WWW.GITHUB.COM/a/b",
    );
  });

  it("rejects a host that does not match the declared origin type", () => {
    expect(originSourceUrl(github("https://evil.example/anthropics/skills"))).toBeNull();
    expect(originSourceUrl(github("https://skills.sh/a/b/c"))).toBeNull();
    expect(
      originSourceUrl({ type: "clawhub", source_url: "https://github.com/a/b" }),
    ).toBeNull();
    // Lookalike hosts must not pass a substring/suffix check.
    expect(originSourceUrl(github("https://github.com.evil.example/a/b"))).toBeNull();
    expect(originSourceUrl(github("https://notgithub.com/a/b"))).toBeNull();
  });

  it("rejects non-http(s) schemes", () => {
    expect(originSourceUrl(github("data:text/html,<script>x</script>"))).toBeNull();
    expect(originSourceUrl(github("javascript:alert(1)"))).toBeNull();
    expect(originSourceUrl(github("ftp://github.com/a/b"))).toBeNull();
  });

  it("rejects malformed and scheme-less values", () => {
    expect(originSourceUrl(github("not a url"))).toBeNull();
    expect(originSourceUrl(github("github.com/a/b"))).toBeNull();
    // A bare ClawHub slug is server-refreshable but not linkable.
    expect(originSourceUrl({ type: "clawhub", source_url: "my-skill" })).toBeNull();
  });

  it("rejects non-import origins even with a well-formed URL", () => {
    expect(
      originSourceUrl({ type: "manual", source_url: "https://github.com/a/b" }),
    ).toBeNull();
    expect(
      originSourceUrl({ type: "runtime_local", source_url: "https://github.com/a/b" }),
    ).toBeNull();
  });

  it("returns null for a missing or empty source_url", () => {
    expect(originSourceUrl(null)).toBeNull();
    expect(originSourceUrl(github(undefined))).toBeNull();
    expect(originSourceUrl(github(""))).toBeNull();
  });
});

// SkillHub's host is deployment configuration, so the allowlist cannot be
// static: these pin that a link is only produced for the configured registry
// and only for URLs under it.
describe("originSourceUrl with SkillHub", () => {
  const base = "https://skillhub.example.invalid";
  const hub = (source_url?: string, version = "1.5.0"): OriginInfo => ({
    type: "skillhub",
    source_url,
    version,
    namespace: "v5-dev",
    slug: "demo",
  });

  it("links a URL under the configured registry", () => {
    expect(originSourceUrl(hub(`${base}/space/v5-dev/demo`), base)).toBe(
      `${base}/space/v5-dev/demo`,
    );
  });

  it("fails closed when the registry is not configured", () => {
    expect(originSourceUrl(hub(`${base}/space/v5-dev/demo`))).toBeNull();
    expect(originSourceUrl(hub(`${base}/space/v5-dev/demo`), "")).toBeNull();
  });

  it("rejects a different host or a lookalike", () => {
    expect(
      originSourceUrl(hub("https://evil.example/space/v5-dev/demo"), base),
    ).toBeNull();
    expect(
      originSourceUrl(hub(`https://${new URL(base).host}.evil.example/x`), base),
    ).toBeNull();
    expect(
      originSourceUrl(hub("https://skillhub.example.invalid.evil.example/x"), base),
    ).toBeNull();
  });

  it("rejects non-http(s) and malformed values", () => {
    expect(originSourceUrl(hub("javascript:alert(1)"), base)).toBeNull();
    expect(originSourceUrl(hub("not a url"), base)).toBeNull();
    expect(originSourceUrl(hub(undefined), base)).toBeNull();
  });
});

describe("originVersion", () => {
  it("returns the installed version only for SkillHub imports", () => {
    expect(originVersion({ type: "skillhub", version: "1.5.0" })).toBe("1.5.0");
    expect(originVersion({ type: "github", version: "1.5.0" })).toBe("");
    expect(originVersion({ type: "skillhub" })).toBe("");
    expect(originVersion(null)).toBe("");
  });
});
