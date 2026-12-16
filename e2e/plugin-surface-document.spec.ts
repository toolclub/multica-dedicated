import { expect, test, type Page } from "@playwright/test";
import { buildSurfaceFrameDocument } from "../packages/views/plugins/surface-document";

const contentOrigin = "https://plugin-content.example.test";

async function mountHost(page: Page) {
  await page.setContent(`<iframe id="surface" sandbox="allow-scripts allow-same-origin"></iframe>
    <script>
      window.surfaceEvents = [];
      const frame = document.querySelector("#surface");
      window.addEventListener("message", event => {
        if (event.source === frame.contentWindow) window.surfaceEvents.push(event.data.type);
      });
    </script>`);
}

async function launch(page: Page, instance: string) {
  const srcdoc = buildSurfaceFrameDocument({
    url: `${contentOrigin}/plugin-surfaces/${instance}`,
    bridgeToken: instance,
  });
  await page.locator("#surface").evaluate((frame, doc) => {
    (frame as HTMLIFrameElement).srcdoc = doc;
  }, srcdoc);
}

function events(page: Page) {
  return page.evaluate(() => (window as unknown as { surfaceEvents: string[] }).surfaceEvents);
}

test.describe("plugin surface document lifecycle", () => {
  test("a host-authored replacement starts a new guest without a navigation failure", async ({ page }) => {
    await page.route(`${contentOrigin}/plugin-surfaces/*`, route => route.fulfill({
      contentType: "text/html",
      body: `<script>
        const channel = new MessageChannel();
        parent.postMessage({
          type: "multica:plugin-bridge-connect", version: 2,
          challenge: location.pathname.split("/").pop()
        }, "*", [channel.port1]);
      </script>`,
    }));
    await mountHost(page);
    const connected = "multica:plugin-bridge-connect";
    await launch(page, "first");
    await expect.poll(() => events(page)).toEqual([connected]);
    await launch(page, "replacement");
    await expect.poll(() => events(page)).toEqual([connected, connected]);
  });

  test("a first-line guest error reaches the listener armed before launch", async ({ page }) => {
    await page.route(`${contentOrigin}/plugin-surfaces/*`, route => route.fulfill({
      contentType: "text/html",
      body: `<script>
        window.addEventListener("error", () => parent.postMessage({ type: "multica:plugin-surface-error" }, "*"));
        throw new Error("plugin failed during bootstrap");
      </script>`,
    }));
    await mountHost(page);
    await launch(page, "failing");
    await expect.poll(() => events(page)).toEqual(["multica:plugin-surface-error"]);
  });
});
