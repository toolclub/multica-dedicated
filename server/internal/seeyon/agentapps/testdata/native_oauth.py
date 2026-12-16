#!/usr/bin/env python3
"""Opt-in Codex OAuth verification in an existing Docker runtime.

The host receives the browser callback and immediately delivers it to the
runtime's own login process. No OAuth code or token is written to disk or logs.
"""

import argparse
import http.server
import os
import pty
import re
import select
import subprocess
import threading
import time
import urllib.parse


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--container", required=True)
    parser.add_argument("--agent", default="agent-a")
    args = parser.parse_args()
    if not re.fullmatch(r"[a-z0-9-]{1,64}", args.agent):
        parser.error("agent must be a lowercase identifier")
    home = "/home/runtime/.multica/figma-validation/" + args.agent + "/codex"
    setup = """import os,sys
from pathlib import Path
p=Path(sys.argv[1]);p.mkdir(parents=True,exist_ok=True,mode=0o700)
config=p/'config.toml'
if not config.exists():
 fd=os.open(config,os.O_WRONLY|os.O_CREAT|os.O_EXCL,0o600)
 with os.fdopen(fd,'w') as f:f.write('mcp_oauth_credentials_store = "file"\\n[mcp_servers.figma]\\nurl = "https://mcp.figma.com/mcp"\\n')
"""
    subprocess.run(["docker", "exec", "-i", args.container, "python3", "-c", setup, home], check=True)
    master, slave = pty.openpty()
    process = subprocess.Popen(
        ["docker", "exec", "-it", "-e", "CODEX_HOME=" + home, args.container,
         "codex", "mcp", "login", "figma", "--no-browser"],
        stdin=slave, stdout=slave, stderr=slave,
    )
    os.close(slave)
    receiver = None
    received = threading.Event()
    buffer = ""
    deadline = time.monotonic() + 300
    try:
        while time.monotonic() < deadline:
            ready, _, _ = select.select([master], [], [], 0.5)
            if ready:
                try:
                    chunk = os.read(master, 16384).decode(errors="replace")
                except OSError:
                    break
                if not chunk:
                    break
                # The CLI disables input echo. Still never print a callback URL.
                if not re.search(r"[?&]code=", chunk):
                    print(chunk, end="", flush=True)
                buffer += chunk
                if receiver is None:
                    match = re.search(r"https://www\.figma\.com/oauth/mcp\?[^\s]+", buffer)
                    if match:
                        authorization = match.group(0)
                        query = urllib.parse.parse_qs(urllib.parse.urlsplit(authorization).query)
                        callback = urllib.parse.urlsplit(query["redirect_uri"][0])
                        state = query["state"][0]
                        if callback.hostname != "127.0.0.1" or callback.scheme != "http":
                            raise RuntimeError("native CLI did not choose a loopback callback")

                        class Handler(http.server.BaseHTTPRequestHandler):
                            def log_message(self, *_):
                                pass

                            def do_GET(self):
                                incoming = urllib.parse.urlsplit(self.path)
                                values = urllib.parse.parse_qs(incoming.query)
                                if (incoming.path != callback.path or values.get("state") != [state]
                                        or received.is_set() or not ("code" in values or "error" in values)):
                                    self.send_error(400)
                                    return
                                received.set()
                                url = urllib.parse.urlunsplit(("http", callback.netloc, incoming.path, incoming.query, ""))
                                # Codex owns a loopback listener inside Docker.
                                # Relay the HTTP callback there; PTY input is
                                # not a reliable callback channel across docker exec.
                                forward = (
                                    "import sys,urllib.request; "
                                    "r=urllib.request.urlopen(sys.stdin.read().strip(),timeout=15); "
                                    "sys.exit(0 if r.status==200 else 1)"
                                )
                                sent = subprocess.run(
                                    ["docker", "exec", "-i", args.container, "python3", "-c", forward],
                                    input=url.encode(), stdout=subprocess.DEVNULL,
                                    stderr=subprocess.DEVNULL, timeout=20,
                                )
                                if sent.returncode != 0:
                                    self.send_error(502, "Could not deliver callback to runtime")
                                    return
                                self.send_response(200)
                                self.send_header("Content-Type", "text/plain; charset=utf-8")
                                self.end_headers()
                                self.wfile.write("授权回调已自动转交到 Docker runtime，可以返回聊天。".encode())
                                print("\nBrowser callback delivered to native CLI.", flush=True)

                        receiver = http.server.HTTPServer(("127.0.0.1", callback.port), Handler)
                        threading.Thread(target=receiver.serve_forever, daemon=True).start()
                        print("\nHost callback receiver ready; state validation enabled.", flush=True)
            if process.poll() is not None:
                break
        if process.poll() is None:
            raise TimeoutError("native OAuth verification timed out")
        print("\nNative OAuth process exit:", process.returncode, flush=True)
        return process.returncode
    finally:
        if receiver:
            receiver.shutdown()
            receiver.server_close()
        if process.poll() is None:
            process.terminate()
            process.wait(timeout=10)
        os.close(master)


if __name__ == "__main__":
    raise SystemExit(main())
