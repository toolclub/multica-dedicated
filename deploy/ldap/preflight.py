#!/usr/bin/env python3
"""Read-only release checks. Never migrates, restarts, or prints Compose secrets."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys


class CheckFailed(Exception):
    pass


def run(args, *, cwd=None, env=None, input=None):
    try:
        result = subprocess.run(args, cwd=cwd, env=env, input=input, text=True,
                                capture_output=True, timeout=45, check=False)
    except (OSError, subprocess.TimeoutExpired):
        raise CheckFailed("release check command could not complete") from None
    if result.returncode:
        # Compose and database errors can contain credentials; keep them local
        # to the process rather than echoing them into an operator's terminal.
        raise CheckFailed("release check command failed; verify the selected env, images and connectivity")
    return result.stdout


def compose_command(options):
    return [*shlex.split(options.compose_bin), "--env-file", str(options.env_file),
            "-f", "docker-compose.ldap.yml",
            *[part for path in options.override for part in ("-f", str(path))],
            "-p", options.project]


def inspect_container(options, service, invoke):
    ids = invoke([options.docker, "ps", "-q", "--filter", "label=com.docker.compose.project=" + options.project,
                  "--filter", "label=com.docker.compose.service=" + service]).split()
    if len(ids) != 1:
        raise CheckFailed("expected exactly one running " + service + " for the selected project")
    return json.loads(invoke([options.docker, "inspect", ids[0]]))[0]


def check(options, invoke=run):
    if not re.fullmatch(r"[0-9a-f]{40}", options.commit):
        raise CheckFailed("--commit must identify the full source commit")
    if not options.env_file.is_file():
        raise CheckFailed("the explicitly selected env file does not exist")
    config = json.loads(invoke([*compose_command(options), "config", "--format", "json"], cwd=options.source))
    services = config["services"]
    backend, frontend = services["backend"], services["frontend"]
    if backend.get("environment", {}).get("AUTH_PROVIDER") != "ldap":
        raise CheckFailed("candidate backend must retain LDAP authentication")
    expected_host, expected_port = options.frontend_bind.rsplit(":", 1)
    ports = frontend.get("ports", [])
    if not any(str(p.get("target")) == "3000" and str(p.get("published")) == expected_port
               and p.get("host_ip", "0.0.0.0") == expected_host for p in ports):
        raise CheckFailed("candidate frontend binding differs from the approved address and port")
    for port in backend.get("ports", []):
        if port.get("host_ip") not in ("127.0.0.1", "::1"):
            raise CheckFailed("backend ports must remain on loopback")

    for service in (backend, frontend):
        image = json.loads(invoke([options.docker, "image", "inspect", service["image"]]))[0]
        labels = image.get("Config", {}).get("Labels", {}) or {}
        if labels.get("org.opencontainers.image.revision") != options.commit:
            raise CheckFailed("candidate application image does not match the approved source commit")

    active_backend = inspect_container(options, "backend", invoke)
    active_environment = dict(value.split("=", 1) for value in active_backend["Config"].get("Env", []) if "=" in value)
    for key in ("JWT_SECRET", "MULTICA_CREDENTIAL_SECRET_KEY", "LDAP_DIRECTORY_ID", "MULTICA_APP_URL", "MULTICA_DAEMON_SERVER_URL"):
        if active_environment.get(key, "") != backend["environment"].get(key, ""):
            raise CheckFailed("candidate identity, secret or public origin differs from the running deployment")

    manifest = invoke([options.docker, "run", "--rm", "--read-only", "--network", "none",
                       "--entrypoint", "/bin/sh", backend["image"], "-c",
                       "cd /app && sha256sum migrations/*.up.sql"])
    image_files = {}
    for line in manifest.splitlines():
        digest, path = line.split(None, 1)
        image_files[Path(path.strip()).name] = digest
    source_files = {p.name: hashlib.sha256(p.read_bytes()).hexdigest()
                    for p in (options.source / "server/migrations").glob("*.up.sql")}
    if not source_files or source_files != image_files:
        raise CheckFailed("candidate migration files differ from the approved source tree")

    postgres = inspect_container(options, "postgres", invoke)
    networks = sorted(postgres["NetworkSettings"]["Networks"])
    if not networks:
        raise CheckFailed("database container has no usable network")
    environment = dict(os.environ)
    environment["DATABASE_URL"] = backend["environment"]["DATABASE_URL"]
    sql = """BEGIN READ ONLY;
SET LOCAL statement_timeout='8s';
SELECT 'APPLIED|' || version FROM schema_migrations ORDER BY version;
SELECT 'INVALID|' || indexrelid::regclass::text FROM pg_index
WHERE NOT indisvalid AND indrelid IN (SELECT oid FROM pg_class WHERE relnamespace='public'::regnamespace);
COMMIT;
"""
    output = invoke([options.docker, "run", "--rm", "--read-only", "-i", "--network", networks[0],
                     "-e", "DATABASE_URL", "--entrypoint", "/bin/sh", postgres["Config"]["Image"],
                     "-c", 'exec psql "$DATABASE_URL" -X -A -t -v ON_ERROR_STOP=1'], env=environment, input=sql)
    applied = {line[8:] for line in output.splitlines() if line.startswith("APPLIED|")}
    if any(line.startswith("INVALID|") for line in output.splitlines()):
        raise CheckFailed("database has invalid indexes; inspect before deploying")
    versions = {name.removesuffix(".up.sql") for name in source_files}
    if applied - versions:
        raise CheckFailed("database migration ledger contains versions absent from the candidate source")
    pending = versions - applied
    if options.require_migrations_applied and pending:
        raise CheckFailed("candidate migrations are still pending; application switching is blocked")
    return {"source_commit": options.commit, "project": options.project,
            "env_file": options.env_file.name, "frontend_bind": options.frontend_bind,
            "database_connection": "verified with candidate credentials",
            "applied_migrations": len(applied), "pending_migrations": len(pending),
            "database_writes": False, "application_switch_performed": False}


def parser():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--source", type=Path, required=True)
    p.add_argument("--env-file", type=Path, required=True)
    p.add_argument("--override", type=Path, action="append", default=[])
    p.add_argument("--project", required=True)
    p.add_argument("--commit", required=True)
    p.add_argument("--frontend-bind", required=True)
    p.add_argument("--docker", default="docker")
    p.add_argument("--compose-bin", default="docker-compose")
    p.add_argument("--require-migrations-applied", action="store_true")
    return p


def main(args=None):
    options = parser().parse_args(args)
    options.source = options.source.resolve()
    options.env_file = options.env_file.resolve()
    try:
        print(json.dumps(check(options), ensure_ascii=False, indent=2))
    except CheckFailed as error:
        print("Preflight failed: " + str(error) + ". No application switch was performed.", file=sys.stderr)
        return 1
    except (OSError, ValueError, KeyError, TypeError):
        print("Preflight failed. No application switch was performed. Check the explicit configuration, image provenance, database credentials and migration ledger.", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
