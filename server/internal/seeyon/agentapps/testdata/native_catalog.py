#!/usr/bin/env python3
"""Read a native Codex app-server's MCP catalog without requesting a model turn."""

import argparse
import json
import os
import select
import subprocess
import time


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--codex-home", required=True)
    args = parser.parse_args()
    env = dict(os.environ, CODEX_HOME=args.codex_home)
    process = subprocess.Popen(["codex", "app-server"], env=env, stdin=subprocess.PIPE,
                               stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)
    buffered = b""
    messages = []

    def send(method, params, request_id=None):
        payload = {"method": method, "params": params}
        if request_id is not None:
            payload["id"] = request_id
        process.stdin.write((json.dumps(payload) + "\n").encode())
        process.stdin.flush()

    def request(method, params, request_id):
        nonlocal buffered
        send(method, params, request_id)
        deadline = time.monotonic() + 75
        while time.monotonic() < deadline:
            if messages:
                message = messages.pop(0)
                if message.get("id") == request_id:
                    if "error" in message:
                        raise RuntimeError("native catalog RPC rejected: " + str(message["error"].get("code")))
                    return message["result"]
                continue
            if not select.select([process.stdout], [], [], 1)[0]:
                continue
            chunk = os.read(process.stdout.fileno(), 65536)
            if not chunk:
                raise RuntimeError("native app-server exited before replying")
            buffered += chunk
            if len(buffered) > 16 << 20:
                raise RuntimeError("native response exceeded catalog limit")
            while b"\n" in buffered:
                line, buffered = buffered.split(b"\n", 1)
                if line.strip():
                    messages.append(json.loads(line))
        raise TimeoutError("native catalog request timed out")

    try:
        request("initialize", {"clientInfo": {"name": "multica-agent-sdk", "version": "0.2.0"},
                               "capabilities": {"experimentalApi": True}}, 1)
        send("initialized", {})
        result = request("mcpServerStatus/list", {"limit": 100}, 2)
        output = []
        for server in result.get("data", []):
            tools = server.get("tools", {})
            output.append({"name": server["name"], "auth_status": server.get("authStatus"),
                           "tool_count": len(tools), "tools": sorted(tools),
                           "resource_count": len(server.get("resources", []))})
        print(json.dumps({"servers": output, "next_cursor": result.get("nextCursor")}, indent=2))
    finally:
        process.terminate()
        try:
            process.wait(timeout=10)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait()


if __name__ == "__main__":
    main()
