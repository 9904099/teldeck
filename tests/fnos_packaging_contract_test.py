#!/usr/bin/env python3
import hashlib
import json
import pathlib
import subprocess
import tempfile
import unittest

ROOT = pathlib.Path(__file__).resolve().parents[1]
PKG = ROOT / "packaging" / "fnos"


class FnosPackagingContract(unittest.TestCase):
    def test_required_package_files_exist(self):
        required = [
            "manifest",
            "config/privilege",
            "config/resource",
            "app/ui/config",
            "app/ui/index.cgi",
            "openresty/teldeck.example.com.conf",
            "openresty/root.conf",
            "cmd/main",
            "cmd/install_init",
            "cmd/install_callback",
            "cmd/upgrade_init",
            "cmd/upgrade_callback",
            "cmd/uninstall_init",
            "cmd/uninstall_callback",
            "cmd/config_init",
            "cmd/config_callback",
            "wizard/install",
            "ICON.PNG",
            "ICON_256.PNG",
            "app/ui/images/icon_64.png",
            "app/ui/images/icon_256.png",
            "build.sh",
            "normalize_fpk.py",
        ]
        for relative in required:
            with self.subTest(relative=relative):
                self.assertTrue((PKG / relative).is_file(), relative)

    def test_manifest_declares_native_x86_service(self):
        manifest = (PKG / "manifest").read_text()
        expected = {
            "appname": "teldeck",
            "display_name": "Teldeck",
            "source": "thirdparty",
            "platform": "x86",
            "maintainer": "9904099",
            "maintainer_url": "https://github.com/9904099/teldeck",
            "desktop_uidir": "ui",
            "desktop_applaunchname": "teldeck.Application",
            "ctl_stop": "true",
            "service_port": "18787",
            "checkport": "true",
        }
        values = {}
        for line in manifest.splitlines():
            if "=" in line and not line.lstrip().startswith("#"):
                key, value = line.split("=", 1)
                values[key.strip()] = value.strip()
        for key, value in expected.items():
            self.assertEqual(values.get(key), value, key)
        self.assertRegex(values.get("version", ""), r"^\d+\.\d+\.\d+$")
        self.assertNotIn("micro_app", values)

    def test_package_runs_as_dedicated_user_and_owns_download_share(self):
        privilege = json.loads((PKG / "config/privilege").read_text())
        self.assertEqual(privilege["defaults"]["run-as"], "package")
        self.assertEqual(privilege["username"], "teldeck")
        self.assertEqual(privilege["groupname"], "teldeck")
        resource = json.loads((PKG / "config/resource").read_text())
        share = resource["data-share"]["shares"][0]
        self.assertEqual(share["name"], "teldeck/downloads")
        self.assertEqual(share["permission"]["rw"], ["teldeck"])
        self.assertEqual(resource["api-scope"], ["trim.file.sharedAccess"])

    def test_fnos_picker_uses_pinned_local_sdk(self):
        sdk = ROOT / "internal/server/web/trim-app-sdk.js"
        self.assertEqual(
            hashlib.sha256(sdk.read_bytes()).hexdigest(),
            "681cf705a0c846362adb567ad2ea155d86cb8e9e92c88e465d682f221ab366b7",
        )
        integration = (ROOT / "internal/server/web/fnos.js").read_text()
        self.assertIn("pickSharedFile", integration)
        self.assertIn("isStandaloneWeb", integration)
        self.assertNotIn("TRIM_API_TOKEN", integration)

    def test_ui_uses_dynamic_same_origin_cgi_redirect(self):
        ui = json.loads((PKG / "app/ui/config").read_text())
        entry = ui[".url"]["teldeck.Application"]
        self.assertEqual(entry["title"], "Teldeck")
        self.assertEqual(entry["type"], "iframe")
        self.assertNotIn("port", entry)
        self.assertEqual(entry["url"], "/cgi/ThirdParty/teldeck/index.cgi")
        self.assertTrue(entry["allUsers"])
        self.assertFalse(entry["noDisplay"])

        with tempfile.TemporaryDirectory() as pkgvar:
            runtime = pathlib.Path(pkgvar) / "runtime"
            runtime.mkdir(parents=True)
            (runtime / "access.origin").write_text("https://teldeck.example.com:18787\n")
            res = subprocess.run(
                ["bash", str(PKG / "app/ui/index.cgi")],
                env={"PATH": "/usr/bin:/bin", "TRIM_PKGVAR": pkgvar},
                capture_output=True,
                text=True,
                check=True,
            )
            self.assertIn("Status: 302 Found", res.stdout)
            self.assertIn("Location: https://teldeck.example.com:18787/", res.stdout)

            (runtime / "access.origin").write_text("http://insecure.example.com\n")
            bad = subprocess.run(
                ["bash", str(PKG / "app/ui/index.cgi")],
                env={"PATH": "/usr/bin:/bin", "TRIM_PKGVAR": pkgvar},
                capture_output=True,
                text=True,
                check=True,
            )
            self.assertIn("Status: 500 Internal Server Error", bad.stdout)

    def test_install_wizard_supports_generic_multi_user_configuration(self):
        wizard = json.loads((PKG / "wizard/install").read_text())
        items = [item for step in wizard for item in step.get("items", [])]
        by_field = {item.get("field"): item for item in items if item.get("field")}
        password = by_field["wizard_admin_password"]
        self.assertEqual(password["type"], "password")
        self.assertNotIn("initValue", password)
        self.assertTrue(any(rule.get("pattern") == r"^[ -~]{12,72}$" for rule in password["rules"]))
        self.assertEqual(by_field["wizard_app_port"]["initValue"], "18787")
        self.assertEqual(by_field["wizard_access_origin"]["initValue"], "https://192.168.1.100:18787")
        self.assertEqual(by_field["wizard_frame_ancestor"]["initValue"], "")
        self.assertEqual(by_field["wizard_remote_listen"]["initValue"], "")

    def test_lifecycle_has_safe_native_contract(self):
        main = PKG / "cmd/main"
        text = main.read_text()
        for marker in [
            "${TRIM_APPDEST}/server/teldeck",
            "${TRIM_PKGVAR}/data",
            "TRIM_DATA_SHARE_PATHS",
            "@appshare/teldeck/downloads",
            "expected_start",
            "process is alive but unhealthy; refusing duplicate start",
            "waiting for process exec",
            "while process_identity_alive",
            "failed to stop pid=",
            "SIGTERM",
            "/api/health",
            'if [ -n "${frame_ancestor}" ]; then',
            "--frame-ancestor",
            "exit 3",
        ]:
            self.assertIn(marker, text)
        self.assertNotIn('while process_matches "${pid}" "${expected_start}" && [ "${count}" -lt 30 ]', text)
        subprocess.run(["bash", "-n", str(main)], check=True)

    def test_callbacks_and_build_script_are_valid_shell(self):
        scripts = list((PKG / "cmd").iterdir()) + [PKG / "build.sh", PKG / "app/ui/index.cgi"]
        for script in scripts:
            with self.subTest(script=script.name):
                subprocess.run(["bash", "-n", str(script)], check=True)
        self.assertIn("-buildvcs=false", (PKG / "build.sh").read_text())
        self.assertNotIn("VERSION:-", (PKG / "build.sh").read_text())
        self.assertIn("normalize_fpk.py", (PKG / "build.sh").read_text())
        self.assertIn("chmod -R u=rwX,go=rX", (PKG / "build.sh").read_text())
        self.assertIn("basename", (PKG / "build.sh").read_text())
        self.assertIn("Teldeck_${VERSION}_x86.fpk", (PKG / "build.sh").read_text())
        self.assertNotIn('sha256sum "${target_fpk}"', (PKG / "build.sh").read_text())
        normalizer = (PKG / "normalize_fpk.py").read_text()
        self.assertIn("hashlib.md5", normalizer)
        self.assertIn("checksum", normalizer)

    def test_uninstall_fails_when_stop_fails(self):
        text = (PKG / "cmd/uninstall_init").read_text()
        self.assertIn("set -eu", text)
        self.assertNotIn("|| true", text)

    def test_install_init_fails_cleanly_when_password_is_missing(self):
        with tempfile.TemporaryDirectory() as directory:
            log = pathlib.Path(directory) / "install.log"
            result = subprocess.run(
                ["bash", str(PKG / "cmd/install_init")],
                env={
                    "PATH": "/usr/bin:/bin",
                    "TRIM_TEMP_LOGFILE": str(log),
                    "wizard_agree_terms": "true",
                    "wizard_app_port": "18787",
                    "wizard_access_origin": "https://teldeck.example.com",
                },
                capture_output=True,
                text=True,
            )
            self.assertEqual(result.returncode, 1)
            self.assertIn("管理员密码至少 12 个字符", log.read_text())
            self.assertNotIn("unbound variable", result.stderr)

    def test_install_init_accepts_generic_origins_ports_and_optional_fields(self):
        valid_cases = [
            {
                "wizard_app_port": "18787",
                "wizard_access_origin": "https://192.0.2.10:18787",
                "wizard_frame_ancestor": "",
                "wizard_remote_listen": "",
            },
            {
                "wizard_app_port": "28443",
                "wizard_access_origin": "https://teldeck.example.com",
                "wizard_frame_ancestor": "https://nas.example.com:5667",
                "wizard_remote_listen": "100.64.0.10:18788",
            },
        ]
        for case in valid_cases:
            env = {
                "PATH": "/usr/bin:/bin",
                "wizard_agree_terms": "true",
                "wizard_admin_password": "valid-password-2026",
            }
            env.update(case)
            with self.subTest(case=case):
                res = subprocess.run(
                    ["bash", str(PKG / "cmd/install_init")],
                    env=env,
                    capture_output=True,
                    text=True,
                )
                self.assertEqual(res.returncode, 0, res.stderr)

    def test_install_init_accepts_upgrade_without_install_wizard_answers(self):
        result = subprocess.run(
            ["bash", str(PKG / "cmd/install_init")],
            env={
                "PATH": "/usr/bin:/bin",
                "TRIM_OLD_APPVER": "1.0.0",
            },
            capture_output=True,
            text=True,
        )
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_install_callback_accepts_upgrade_without_install_wizard_answers(self):
        result = subprocess.run(
            ["bash", str(PKG / "cmd/install_callback")],
            env={
                "PATH": "/usr/bin:/bin",
                "TRIM_OLD_APPVER": "1.0.0",
            },
            capture_output=True,
            text=True,
        )
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_install_init_rejects_unsafe_origin_password_and_remote_port(self):
        base = {
            "PATH": "/usr/bin:/bin",
            "wizard_agree_terms": "true",
            "wizard_app_port": "18787",
            "wizard_access_origin": "https://teldeck.example.com",
            "wizard_admin_password": "valid-password-2026",
            "wizard_remote_listen": "100.64.0.10:18788",
        }
        cases = [
            {"wizard_app_port": "443"},
            {"wizard_app_port": "70000"},
            {"wizard_access_origin": "http://teldeck.example.com"},
            {"wizard_access_origin": "https://host/path:18787"},
            {"wizard_access_origin": "https://user@host:18787"},
            {"wizard_access_origin": "https://host,DNS:extra.example:18787"},
            {"wizard_frame_ancestor": "http://nas.example.com"},
            {"wizard_frame_ancestor": "https://nas.example.com/desktop"},
            {"wizard_admin_password": "x" * 73},
            {"wizard_admin_password": "密" * 5},
            {"wizard_admin_password": "valid-password\nsecond-line"},
            {"wizard_remote_listen": "0.0.0.0:18788"},
            {"wizard_remote_listen": "localhost:18788"},
            {"wizard_remote_listen": "100.64.0.10:99999"},
            {"wizard_remote_listen": "100.64.0.10:80"},
            {"wizard_remote_listen": "127.0.0.1:18788"},
            {"wizard_remote_listen": "224.0.0.1:18788"},
            {"wizard_remote_listen": "remote.example:18788"},
        ]
        for changes in cases:
            env = dict(base)
            env.update(changes)
            with self.subTest(changes=changes):
                result = subprocess.run(
                    ["bash", str(PKG / "cmd/install_init")],
                    env=env,
                    capture_output=True,
                    text=True,
                )
                self.assertEqual(result.returncode, 1)

    def test_upgrade_callback_preserves_existing_origin_and_tightens_permissions(self):
        text = (PKG / "cmd/upgrade_callback").read_text()
        self.assertIn('find "${root}" -xdev -type d -exec chmod 700 {} +', text)
        self.assertIn('find "${root}" -xdev -type f -exec chmod 600 {} +', text)
        self.assertIn('chmod 644 "${public_certificate}"', text)

        with tempfile.TemporaryDirectory() as pkgvar:
            data_tls = pathlib.Path(pkgvar) / "data" / "tls"
            runtime = pathlib.Path(pkgvar) / "runtime"
            data_tls.mkdir(parents=True)
            runtime.mkdir(parents=True)
            cert = data_tls / "server.crt"
            key = data_tls / "server.key"
            cert.write_text("cert")
            key.write_text("key")
            cert.chmod(0o600)
            key.chmod(0o644)
            (runtime / "access.origin").write_text("https://custom.example.com:18787\n")
            (runtime / "web.access").write_text("https://custom.example.com:18787\nhttps://nas.example.com\n")

            subprocess.run(
                ["bash", str(PKG / "cmd/upgrade_callback")],
                env={"PATH": "/usr/bin:/bin", "TRIM_PKGVAR": pkgvar},
                check=True,
            )
            self.assertEqual(
                (runtime / "web.access").read_text(),
                "https://custom.example.com:18787\nhttps://nas.example.com\n",
            )
            self.assertEqual(cert.stat().st_mode & 0o777, 0o644)
            self.assertEqual(key.stat().st_mode & 0o777, 0o600)

    def test_openresty_contract_preserves_public_host_and_real_client_ip(self):
        proxy = (PKG / "openresty/root.conf").read_text()
        self.assertIn("proxy_pass https://127.0.0.1:18787", proxy)
        self.assertIn("proxy_set_header Host $host", proxy)
        self.assertIn("set $teldeck_client_ip $remote_addr", proxy)
        self.assertIn("proxy_set_header X-Real-IP $teldeck_client_ip", proxy)
        self.assertIn("proxy_ssl_verify off", proxy)

    def test_uninstall_propagates_stop_failure(self):
        text = (PKG / "cmd/uninstall_init").read_text()
        self.assertIn('exec "${main}" stop', text)

    def test_runbook_matches_thirty_second_stop_window(self):
        text = (PKG / "README.md").read_text()
        self.assertIn("最多等待 30 秒", text)
        self.assertNotIn("最多等待 15 秒", text)

    def test_build_output_is_ignored(self):
        ignored = (ROOT / ".gitignore").read_text()
        self.assertIn("/packaging/fnos/build/", ignored)
        self.assertIn("/packaging/fnos/*.fpk", ignored)

    def test_icons_are_valid_png_assets(self):
        for relative in [
            "ICON.PNG",
            "ICON_256.PNG",
            "app/ui/images/icon_64.png",
            "app/ui/images/icon_256.png",
        ]:
            icon = PKG / relative
            with self.subTest(relative=relative):
                self.assertEqual(icon.read_bytes()[:8], b"\x89PNG\r\n\x1a\n")


if __name__ == "__main__":
    unittest.main()
