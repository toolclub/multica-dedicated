#!/usr/bin/env python3
"""Opt-in Pi admission diagnostics; uses fresh profiles and never retains tokens."""

import argparse
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--pi", default="pi", help="explicit native Pi executable")
    parser.add_argument("--timeout", type=int, default=25)
    args = parser.parse_args()
    if os.environ.get("MULTICA_RUN_REAL_AGENT_SMOKE") != "1":
        parser.error("set MULTICA_RUN_REAL_AGENT_SMOKE=1 before CLI lookup or network access")
    executable = shutil.which(args.pi)
    if executable is None:
        parser.error("Pi executable was not found")
    if not 5 <= args.timeout <= 60:
        parser.error("timeout must be between 5 and 60 seconds")
    report = {"client_identity": "pi", "credential_source": "fresh-isolated-profiles", "checks": []}
    with tempfile.TemporaryDirectory(prefix="multica-pi-admission-") as temporary:
        root = Path(temporary)
        home = root / "home"
        home.mkdir(mode=0o700)
        version_env = dict(os.environ, HOME=str(home), PI_CODING_AGENT_DIR=str(root / "version"),
                           PI_SKIP_VERSION_CHECK="1", PI_TELEMETRY="0")
        version = subprocess.run([executable, "--version"], env=version_env, cwd=root,
                                 capture_output=True, timeout=10, check=True)
        match = re.search(rb"[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?", version.stdout)
        if not match:
            raise RuntimeError("Pi did not report a semantic version")
        report["cli_version"] = match.group().decode()
        for mode in ["default", "cimd"]:
            profile = root / mode
            profile.mkdir(mode=0o700)
            server = {"url": "https://mcp.figma.com/mcp"}
            if mode == "cimd":
                server["oauth"] = {"clientRegistration": "cimd"}
            descriptor = os.open(profile / "mcp.json", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
            with os.fdopen(descriptor, "w") as stream:
                json.dump({"mcpServers": {"figma": server}}, stream)
            env = dict(version_env, PI_CODING_AGENT_DIR=str(profile))
            timed_out = False
            try:
                result = subprocess.run([executable, "mcp", "login", "figma", "--timeout", str(args.timeout)],
                                        env=env, cwd=root, capture_output=True, timeout=args.timeout + 10)
                output = (result.stdout + result.stderr).decode(errors="replace")
                code = result.returncode
            except subprocess.TimeoutExpired as error:
                timed_out = True
                output = ((error.stdout or b"") + (error.stderr or b"")).decode(errors="replace")
                code = None
            check = {"registration_mode": mode, "exit_code": code}
            status = re.search(r"dynamic client registration failed with status ([0-9]{3})", output)
            if status:
                check.update(outcome="registration_denied", http_status=int(status.group(1)))
            elif "does not support Client ID Metadata Documents for public clients" in output:
                check["outcome"] = "cimd_unsupported"
            elif re.search(r"https://www\.figma\.com/oauth/mcp\?", output):
                check["outcome"] = "user_consent_not_verified"
            elif timed_out:
                check["outcome"] = "request_timed_out"
            elif code == 0:
                check["outcome"] = "inspect_native_result"
            else:
                check["outcome"] = "native_error"
            report["checks"].append(check)
    report["tokens_retained"] = False
    print(json.dumps(report, indent=2))


if __name__ == "__main__":
    main()
