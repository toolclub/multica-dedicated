// Serves the QA runtime's last verified release; never mounts a worker HOME.
import fs from "node:fs";
import http from "node:http";
import path from "node:path";
import { pathToFileURL } from "node:url";
const root = "/release";
let liveID, app;
http
  .createServer(async (req, res) => {
    try {
      const id = fs.readFileSync(path.join(root, "current"), "utf8").trim();
      if (!/^[a-f0-9-]{36}$/.test(id)) throw Error("No valid release");
      const dir = path.join(root, id),
        receipt = JSON.parse(
          fs.readFileSync(path.join(dir, "release.json"), "utf8"),
        );
      if (req.url === "/health") {
        res.writeHead(200, { "content-type": "application/json" });
        res.end(JSON.stringify(receipt));
        return;
      }
      if (liveID !== id) {
        const [backend, frontend] = await Promise.all(
          ["addressbook-api.mjs", "addressbook-ui.mjs"].map(
            (f) => import(pathToFileURL(path.join(dir, f)).href),
          ),
        );
        app = backend.createServer(frontend.render);
        liveID = id;
      }
      // The published demo has one synthetic team identity. Only the private
    // test harness may inject alternate viewers when exercising the module.
    delete req.headers["x-fixture-viewer"];
    app.emit("request", req, res);
    } catch {
      res.writeHead(503, { "content-type": "text/plain" });
      res.end("No verified address book release has been deployed yet.");
    }
  })
  .listen(8081, "0.0.0.0");
