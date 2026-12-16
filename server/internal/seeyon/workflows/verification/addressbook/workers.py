#!/usr/bin/env python3
"""Provision real local daemon containers and role-specific fixture workspaces."""

import argparse
import hashlib
import json
import os
import secrets
import shutil
import socket
import subprocess
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
from pathlib import Path

ROLES = ("frontend", "backend", "qa")
HERE = Path(__file__).resolve().parent
OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def command(args, *, data=None):
    return subprocess.run(
        args, input=data, check=True, text=True, capture_output=True
    ).stdout.strip()


def api(origin, path, *, who=None, ws=None, method="GET", body=None):
    hdr = {"Content-Type": "application/json"}
    if who:
        hdr["Authorization"] = "Bearer " + who
    if ws:
        hdr["X-Workspace-ID"] = ws
    req = urllib.request.Request(
        origin + path,
        headers=hdr,
        method=method,
        data=None if body is None else json.dumps(body).encode(),
    )
    try:
        with OPENER.open(req, timeout=10) as res:
            raw = res.read()
            return json.loads(raw) if raw else None
    except urllib.error.HTTPError as exc:
        raise RuntimeError(f"{method} {path}: HTTP {exc.code}") from None


def write_json(path, obj):
    tmp = path.with_suffix(".tmp")
    tmp.write_text(json.dumps(obj, indent=2, ensure_ascii=False))
    tmp.replace(path)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--directory", type=Path, required=True)
    parser.add_argument("--project", default="multica-addressbook-1205")
    parser.add_argument("--slug", default="addressbook-guided")
    args = parser.parse_args()
    os.umask(0o077)
    root = args.directory.resolve()
    if any((p / ".git").exists() for p in (root, *root.parents)):
        parser.error(
            "Use a dedicated fixture directory outside Git for local credentials"
        )
    root.mkdir(parents=True, exist_ok=True)
    project = args.project
    compose_file = root / "workers.compose.json"
    existing = command(
        [
            "docker",
            "ps",
            "-a",
            "--filter",
            "label=com.docker.compose.project=" + project + "-roles",
            "--format",
            '{{.Label "com.docker.compose.project.config_files"}}',
        ]
    ).splitlines()
    if any(Path(f).resolve() != compose_file for f in existing):
        raise RuntimeError(
            "A worker group with this name already uses a different fixture directory"
        )

    def service(name):
        cid = command(
            [
                "docker",
                "ps",
                "-q",
                "--filter",
                f"label=com.docker.compose.project={project}",
                "--filter",
                f"label=com.docker.compose.service={name}",
            ]
        )
        if not cid or "\n" in cid:
            raise RuntimeError(f"Expected one local {name} service")
        return cid

    web, backend, ldap = (service(x) for x in ["frontend", "backend", "ldap"])
    web_bind = json.loads(
        command(
            ["docker", "inspect", web, "--format", "{{json .NetworkSettings.Ports}}"]
        )
    )["3000/tcp"]
    if len(web_bind) != 1 or web_bind[0]["HostIp"] != "127.0.0.1":
        raise RuntimeError("Only isolated loopback LDAP stacks are supported")
    origin = "http://127.0.0.1:" + web_bind[0]["HostPort"]
    if api(origin, "/api/config").get("auth_provider") != "ldap":
        raise RuntimeError("Expected local LDAP test stack")
    admin = api(
        origin,
        "/auth/ldap",
        method="POST",
        body={"username": "admin", "password": "admin"},
    )["token"]
    ws = next(
        row["id"]
        for row in api(origin, "/api/workspaces", who=admin)
        if row["slug"] == args.slug
    )
    network = project + "_default"
    container_image = command(
        ["docker", "inspect", web, "--format", "{{.Config.Image}}"]
    )
    public = root / "workers.json"
    specification = root / "scenarios"
    specification.mkdir(exist_ok=True)
    state = (
        json.loads(public.read_text())
        if public.exists()
        else {
            "workspace_id": ws,
            "slug": args.slug,
            "compose_project": project + "-roles",
            "roles": {},
        }
    )
    if state["workspace_id"] != ws or state["compose_project"] != project + "-roles":
        raise RuntimeError("Fixture is owned by a different workspace")
    config = {
        "name": state["compose_project"],
        "networks": {"default": {"name": network, "external": True}},
        "services": {},
    }
    # The repeated front-end review asks for the visible effective scope.
    # Generate the second version from the v1 implementation to keep the patch explicit.
    v1 = (HERE / "business/frontend/addressbook-ui.mjs").read_text()
    needle = "    feedback +"
    if v1.count(needle) != 1:
        raise RuntimeError(
            "The canned frontend rework no longer applies to this source"
        )
    v2 = v1.replace(
        needle,
        """    '<p id="search-scope">当前范围：' +
    escapeHTML(departments.find(d => d.id === selected)?.name || "未选择") +
    " · " + (params.get("includeChildren") === "true" ? "包含下级部门" : "仅本部门") +
    "</p>" +
    feedback +""",
    )
    digests = {
        src.name: hashlib.sha256(src.read_bytes()).hexdigest()
        for src in (HERE / "business").glob("*/*.mjs")
    }
    digests["addressbook-ui-v2.mjs"] = hashlib.sha256(v2.encode()).hexdigest()
    credentials = {}
    for role in ROLES:
        directory = root / role
        for p in ["home/.multica", "bin", "templates", "v8-" + role]:
            (directory / p).mkdir(parents=True, exist_ok=True)
        (directory / "role").write_text(role)
        secret = directory / "local-password"
        first = not secret.exists()
        if first:
            secret.write_text(secrets.token_urlsafe(24))
        password = secret.read_text()
        uid = "v8-" + role + "-" + ws[:8]
        dn = "uid=" + uid + ",ou=people,dc=workflow,dc=test"
        found = command(
            [
                "docker",
                "exec",
                ldap,
                "sh",
                "-c",
                'ldapsearch -x -LLL -D cn=admin,dc=workflow,dc=test -w "$LDAP_ADMIN_PASSWORD" -b ou=people,dc=workflow,dc=test "$1" dn',
                "ldapsearch",
                "(uid=" + uid + ")",
            ]
        )
        if "dn: " + dn not in found:
            ldif = "\n".join(
                [
                    "dn: " + dn,
                    "objectClass: inetOrgPerson",
                    "cn: V8 fixture " + role,
                    "sn: " + role,
                    "uid: " + uid,
                    "mail: " + uid + "@workflow.test",
                    "employeeType: active",
                    "userPassword: " + password,
                    "",
                    "",
                ]
            )
            command(
                [
                    "docker",
                    "exec",
                    "-i",
                    ldap,
                    "sh",
                    "-c",
                    'ldapadd -x -D cn=admin,dc=workflow,dc=test -w "$LDAP_ADMIN_PASSWORD"',
                ],
                data=ldif,
            )
        login = api(
            origin,
            "/auth/ldap",
            method="POST",
            body={"username": uid, "password": password},
        )
        credentials[role] = login["token"]
        memberships = api(origin, "/api/workspaces", who=login["token"])
        if ws not in {item["id"] for item in memberships}:
            invite = api(
                origin,
                "/api/workspaces/" + ws + "/members",
                who=admin,
                ws=ws,
                method="POST",
                body={"email": login["user"]["email"], "role": "member"},
            )
            api(
                origin,
                "/api/invitations/" + invite["id"] + "/accept",
                who=login["token"],
                method="POST",
                body={},
            )
        write_json(
            directory / "home/.multica/config.json",
            {
                "workspace_id": ws,
                "server_url": "http://frontend:3000",
                "app_url": origin,
                "token": login["token"],
            },
        )
        # Only this executor's source templates are available in its container.
        for src in (HERE / "business" / role).glob("*"):
            shutil.copy2(src, directory / "templates" / src.name)
        if role == "frontend":
            (directory / "templates/addressbook-ui-v2.mjs").write_text(v2)
        write_json(directory / "source-digests.json", digests)
        shutil.copy2(HERE / "provider.mjs", directory / "bin/claude")
        (directory / "bin/claude").chmod(0o700)
        cli = directory / "bin/multica"
        candidate = command(["docker", "inspect", backend, "--format", "{{.Image}}"])
        stamp = directory / "cli-image"
        if not cli.exists() or not stamp.exists() or stamp.read_text() != candidate:
            staging = directory / "bin/multica.candidate"
            command(["docker", "cp", backend + ":/app/multica", str(staging)])
            staging.chmod(0o700)
            staging.replace(cli)
            stamp.write_text(candidate)
        daemon = str(uuid.uuid5(uuid.UUID(ws), "multi-runtime-v1:" + role))
        (directory / "workspace-id").write_text(ws)
        state["roles"][role] = {
            **state["roles"].get(role, {}),
            "owner_id": login["user"]["id"],
            "daemon_id": daemon,
            "workdir": "/fixture/v8-" + role,
        }
        config["services"]["worker-" + role] = {
            "image": container_image,
            "user": "0:0",
            "hostname": "v8-" + role,
            "entrypoint": ["/fixture/bin/multica"],
            "command": [
                "daemon",
                "start",
                "--foreground",
                "--server-url",
                "http://backend:8080",
                "--workspaces-root",
                "/fixture/v8-" + role,
                "--poll-interval",
                "1s",
                "--heartbeat-interval",
                "5s",
                "--max-concurrent-tasks",
                "1",
                "--no-auto-update",
                "--no-auto-reload",
            ],
            "environment": {
                "HOME": "/fixture/home",
                "PATH": "/fixture/bin:/usr/local/bin:/usr/bin:/bin",
                "MULTICA_DAEMON_ID": daemon,
                "MULTICA_AGENT_RUNTIME_NAME": "v8-" + role,
                "MULTICA_GC_ENABLED": "false",
                "IS_SANDBOX": "1",
            },
            "volumes": [
                str(directory) + ":/fixture",
                str(specification) + ":/scenario:ro",
            ],
            "restart": "no",
            "healthcheck": {"disable": True},
        }
    releases = root / "qa" / "deploy"
    releases.mkdir(exist_ok=True)
    shutil.copy2(HERE / "preview.mjs", root / "preview.mjs")
    if state.get("demo_origin"):
        previous = urllib.parse.urlparse(state["demo_origin"])
        if previous.hostname != "127.0.0.1" or not previous.port:
            raise ValueError("Invalid stored local preview origin")
        preview_port = previous.port
    else:
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            preview_port = listener.getsockname()[1]
    config["services"]["addressbook-demo"] = {
        "image": container_image,
        "user": "0:0",
        "entrypoint": ["/usr/local/bin/node", "/preview.mjs"],
        "ports": [f"127.0.0.1:{preview_port}:8081"],
        "volumes": [
            str(releases) + ":/release:ro",
            str(root / "preview.mjs") + ":/preview.mjs:ro",
        ],
        "restart": "no",
        "healthcheck": {"disable": True},
    }
    compose = compose_file
    write_json(compose, config)
    command(
        [
            "docker",
            "compose",
            "-f",
            str(compose),
            "up",
            "-d",
            "--no-deps",
            *config["services"],
        ]
    )
    deadline = time.monotonic() + 70
    for role in ROLES:
        who = credentials[role]
        meta = state["roles"][role]
        while True:
            runtimes = api(origin, "/api/runtimes", who=who, ws=ws)
            runtime = next(
                (
                    r
                    for r in runtimes
                    if r["daemon_id"] == meta["daemon_id"]
                    and r["provider"] == "claude"
                    and r["status"] == "online"
                ),
                None,
            )
            if runtime:
                break
            if time.monotonic() > deadline:
                raise RuntimeError("Runtime did not register: " + role)
            time.sleep(0.5)
        if runtime["owner_id"] != meta["owner_id"]:
            raise RuntimeError("Unexpected runtime owner")
        meta["runtime_id"] = runtime["id"]
        api(
            origin,
            "/api/runtimes/" + runtime["id"],
            who=who,
            ws=ws,
            method="PATCH",
            body={"visibility": "public", "custom_name": "V8 " + role + " fixture"},
        )
        agent_name = "V8 通讯录 " + role + " 本地验证"
        agents = api(origin, "/api/agents", who=who, ws=ws)
        agent = next(
            (
                a
                for a in agents
                if a["name"] == agent_name and a["runtime_id"] == runtime["id"]
            ),
            None,
        )
        if agent is None:
            agent = api(
                origin,
                "/api/agents",
                who=who,
                ws=ws,
                method="POST",
                body={
                    "name": agent_name,
                    "description": "Local deterministic address book implementation and evidence fixture.",
                    "instructions": "Perform the isolated address book fixture work and publish tested evidence.",
                    "runtime_id": runtime["id"],
                    "permission_mode": "public_to",
                    "invocation_targets": [
                        {"target_type": "workspace", "target_id": ws}
                    ],
                    "max_concurrent_tasks": 1,
                },
            )
        meta["agent_id"] = agent["id"]
        (root / role / "agent-id").write_text(agent["id"])
    demo_port = command(
        ["docker", "compose", "-f", str(compose), "port", "addressbook-demo", "8081"]
    )
    state["demo_origin"] = "http://" + demo_port
    for role in ROLES:
        write_json(root / role / "worker-identities.json", state["roles"])
    write_json(public, state)
    print(json.dumps(state, indent=2, ensure_ascii=False))


if __name__ == "__main__":
    main()
