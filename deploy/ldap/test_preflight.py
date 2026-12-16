import argparse
import hashlib
import json
from pathlib import Path
import tempfile
import unittest
from unittest import mock

import preflight
import importlib.util

SPEC = importlib.util.spec_from_file_location("update_apps", Path(__file__).with_name("update-apps.py"))
update_apps = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(update_apps)


class ReleaseChecks(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        source = Path(self.temp.name)
        (source / "server/migrations").mkdir(parents=True)
        self.sql = source / "server/migrations/seeyon_044_test.up.sql"
        self.sql.write_text("SELECT 1;\n")
        self.env = source / ".env"
        self.env.write_text("JWT_SECRET=never-print-this\n")
        (source / "docker-compose.ldap.yml").write_text("services: {}\n")
        self.options = argparse.Namespace(source=source, env_file=self.env, override=[], project="multica-ldap",
                                          commit="a" * 40, frontend_bind="192.168.1.20:28198",
                                          docker="docker", compose_bin="docker-compose", require_migrations_applied=False)
        self.environment = {"AUTH_PROVIDER": "ldap", "DATABASE_URL": "postgres://user:secret@postgres/db",
                            "JWT_SECRET": "never-print-this", "LDAP_DIRECTORY_ID": "test-directory"}
        self.active_environment = dict(self.environment)
        self.image_commit = "a" * 40
        self.config = {"services": {
            "backend": {"image": "backend:candidate", "environment": self.environment,
                        "ports": [{"host_ip": "127.0.0.1", "target": 8080, "published": "28097"}]},
            "frontend": {"image": "web:candidate", "ports": [{"host_ip": "192.168.1.20", "target": 3000, "published": "28198"}]},
        }}
        self.applied = "APPLIED|seeyon_044_test\n"
        self.calls = []

    def invoke(self, args, **kwargs):
        self.calls.append((args, kwargs))
        if args[-3:] == ["config", "--format", "json"]:
            return json.dumps(self.config)
        if args[:3] == ["docker", "image", "inspect"]:
            return json.dumps([{"Config": {"Labels": {"org.opencontainers.image.revision": self.image_commit}}}])
        if args[:2] == ["docker", "ps"]:
            return "backend-id" if args[-1].endswith("=backend") else "postgres-id"
        if args[:2] == ["docker", "inspect"]:
            if args[2] == "backend-id":
                return json.dumps([{"Config": {"Env": [key + "=" + value for key, value in self.active_environment.items()]}}])
            return json.dumps([{"NetworkSettings": {"Networks": {"multica-ldap_default": {}}}, "Config": {"Image": "postgres:existing"}}])
        if "sha256sum" in args[-1]:
            return hashlib.sha256(self.sql.read_bytes()).hexdigest() + "  migrations/" + self.sql.name
        if "psql" in args[-1]:
            self.assertIn("BEGIN READ ONLY;", kwargs["input"])
            self.assertIn("--read-only", args)
            self.assertEqual(kwargs["env"]["DATABASE_URL"], self.environment["DATABASE_URL"])
            self.assertNotIn(self.environment["DATABASE_URL"], args)
            return self.applied
        if "up" in args:
            self.assertEqual(args[-6:], ["up", "-d", "--no-deps", "--no-build", "backend", "frontend"])
            return ""
        self.fail("unexpected command shape")

    def test_success_checks_candidate_credentials_without_printing_secrets(self):
        result = preflight.check(self.options, self.invoke)
        self.assertEqual(result["pending_migrations"], 0)
        self.assertFalse(result["database_writes"])
        self.assertNotIn("never-print-this", json.dumps(result))

    def test_wrong_frontend_binding_blocks_before_database_or_application_changes(self):
        self.options.frontend_bind = "127.0.0.1:28098"
        with self.assertRaisesRegex(preflight.CheckFailed, "binding"):
            preflight.check(self.options, self.invoke)
        self.assertEqual(len(self.calls), 1)

    def test_pending_migration_blocks_application_switch(self):
        self.applied = ""
        with self.assertRaisesRegex(preflight.CheckFailed, "pending"):
            update_apps.update(self.options, self.invoke)
        self.assertFalse(any("up" in args for args, _ in self.calls))

    def test_successful_preflight_precedes_application_only_switch(self):
        update_apps.update(self.options, self.invoke)
        command = self.calls[-1][0]
        self.assertEqual(command[-6:], ["up", "-d", "--no-deps", "--no-build", "backend", "frontend"])
        self.assertIn(str(self.env.resolve()), command)
        self.assertNotIn("postgres", command)
        self.assertNotIn("redis", command)

    def test_database_connection_failure_blocks_switch_and_redacts_output(self):
        def failing(args, **kwargs):
            if args[:2] == ["docker", "run"] and "psql" in args[-1]:
                raise preflight.CheckFailed("candidate database check failed")
            return self.invoke(args, **kwargs)
        with self.assertRaises(preflight.CheckFailed):
            update_apps.update(self.options, failing)
        self.assertFalse(any("up" in args for args, _ in self.calls))
        completed = mock.Mock(returncode=1, stdout="", stderr="password never-print-this")
        with mock.patch.object(preflight.subprocess, "run", return_value=completed):
            with self.assertRaises(preflight.CheckFailed) as caught:
                preflight.run(["docker", "inspect"])
        self.assertNotIn("never-print-this", str(caught.exception))

    def test_unknown_migration_blocks_downgrade(self):
        self.applied += "APPLIED|newer_version\n"
        with self.assertRaisesRegex(preflight.CheckFailed, "absent"):
            preflight.check(self.options, self.invoke)

    def test_invalid_index_blocks_switch(self):
        self.applied += "INVALID|broken_index\n"
        with self.assertRaisesRegex(preflight.CheckFailed, "invalid indexes"):
            update_apps.update(self.options, self.invoke)

    def test_changed_signing_secret_blocks_switch(self):
        self.environment["JWT_SECRET"] = "accidentally-rotated-secret"
        with self.assertRaisesRegex(preflight.CheckFailed, "differs"):
            update_apps.update(self.options, self.invoke)
        self.assertFalse(any("up" in args for args, _ in self.calls))

    def test_wrong_image_commit_blocks_switch(self):
        self.image_commit = "b" * 40
        with self.assertRaisesRegex(preflight.CheckFailed, "source commit"):
            update_apps.update(self.options, self.invoke)

    def test_configuration_changed_during_preflight_blocks_switch(self):
        def changing(args, **kwargs):
            output = self.invoke(args, **kwargs)
            if args[:2] == ["docker", "run"] and "psql" in args[-1]:
                self.env.write_text("JWT_SECRET=changed-during-probe\n")
            return output
        with self.assertRaisesRegex(preflight.CheckFailed, "changed during"):
            update_apps.update(self.options, changing)
        self.assertFalse(any("up" in args for args, _ in self.calls))


if __name__ == "__main__":
    unittest.main()
