#!/usr/bin/env python3
"""Gate an application-only Compose update on successful read-only checks."""

import hashlib
import sys

from preflight import CheckFailed, check, compose_command, parser, run


def update(options, invoke=run):
    options.source = options.source.resolve()
    options.env_file = options.env_file.resolve()
    options.require_migrations_applied = True
    files = [options.env_file, options.source / "docker-compose.ldap.yml",
             *[path if path.is_absolute() else options.source / path for path in options.override]]
    configuration = {path: hashlib.sha256(path.read_bytes()).digest() for path in files}
    result = check(options, invoke)
    if any(hashlib.sha256(path.read_bytes()).digest() != digest for path, digest in configuration.items()):
        raise CheckFailed("deployment configuration changed during preflight")
    invoke([*compose_command(options), "up", "-d", "--no-deps", "--no-build", "backend", "frontend"], cwd=options.source)
    return result


def main(args=None):
    options = parser().parse_args(args)
    try:
        update(options)
    except (CheckFailed, OSError, ValueError, KeyError, TypeError):
        print("Application update failed. Inspect application health and retain previous images/configuration for rollback.", file=sys.stderr)
        return 1
    print("Application containers updated. Verify health commit, public routing, login and runtime recovery before restoring traffic.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
