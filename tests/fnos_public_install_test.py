import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

PKG = Path(__file__).resolve().parents[1] / 'packaging/fnos'

class PublicInstall(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.dest = self.root / 'app'
        shutil.copytree(PKG / 'app', self.dest)
        # Only hashing is stubbed in this hook test. Final canary uses the real binary.
        binary = self.dest / 'server/teldeck'
        binary.write_text('#!/bin/sh\nread -r password\nprintf "%s\\n" "fixture-hash"\n')
        binary.chmod(0o755)
        self.var = self.root / 'var'
        self.env = dict(os.environ, TRIM_APPDEST=str(self.dest), TRIM_PKGVAR=str(self.var),
                        wizard_app_port='18787', wizard_agree_terms='true',
                        wizard_admin_password='public-test-password',
                        wizard_access_origin='https://files.example.net:18787',
                        wizard_frame_origin='https://desktop.example.net:5667', wizard_remote_listen='')

    def call(self, hook, env=None):
        return subprocess.run(['bash', str(PKG / 'cmd' / hook)], env=env or self.env, capture_output=True, text=True)

    def test_fresh_install_saves_origin_certificate_and_desktop_redirect(self):
        self.assertEqual(self.call('install_init').returncode, 0)
        result = self.call('install_callback')
        self.assertEqual(result.returncode, 0, result.stderr)
        runtime = self.var / 'runtime'
        self.assertEqual((runtime / 'web.access').read_text(), 'https://files.example.net:18787\nhttps://desktop.example.net:5667\n')
        self.assertEqual((runtime / 'remote.listen').read_text(), '\n')
        cert = subprocess.check_output(['openssl', 'x509', '-in', str(self.var / 'data/tls/server.crt'), '-noout', '-ext', 'subjectAltName'], text=True)
        self.assertIn('DNS:files.example.net', cert)
        cgi = subprocess.check_output(['bash', str(self.dest / 'ui/index.cgi')], text=True)
        self.assertIn('href="https://files.example.net:18787/"', cgi)
        self.assertIn('target="_blank"', cgi)
        self.assertIn('rel="noopener noreferrer"', cgi)
        self.assertNotIn('Location:', cgi)
        for name in ['data/tls/server.key', 'data/auth/password.bcrypt', 'runtime/web.access']:
            self.assertEqual((self.var / name).stat().st_mode & 0o777, 0o600)

    def test_upgrade_preserves_all_user_state_and_rebuilds_redirect(self):
        (self.var / 'runtime').mkdir(parents=True)
        (self.var / 'data/tls').mkdir(parents=True)
        fixtures={'runtime/web.access': b'https://mine.example.net:18787\nhttps://desktop.example.net\n', 'runtime/access.origin':b'https://mine.example.net:18787\n', 'runtime/remote.listen':b'\n', 'data/tls/server.key':b'fixture-key', 'data/tls/server.crt':b'fixture-cert', 'data/session-fixture':b'non-account-fixture'}
        for name,data in fixtures.items(): (self.var / name).write_bytes(data)
        env=dict(os.environ, TRIM_APPDEST=str(self.dest), TRIM_PKGVAR=str(self.var), TRIM_OLD_APPVER='1.0.0')
        for hook in ['install_init', 'install_callback', 'upgrade_callback']:
            result=self.call(hook,env)
            self.assertEqual(result.returncode,0,result.stderr)
        for name,data in fixtures.items(): self.assertEqual((self.var/name).read_bytes(),data,name)
        self.assertIn('href="https://mine.example.net:18787/"', subprocess.check_output(['bash',str(self.dest/'ui/index.cgi')],text=True))

    def test_invalid_origins_and_remote_addresses_fail_closed(self):
        for value in ['http://host', 'https://user@host', 'https://host/path', 'https://host:0', 'https://host:65536', 'https://host\r\nX: value', 'https://host,DNS:injected', 'https://-host', 'https://999.1.1.1', 'https://UPPER.example', 'https://host:443', 'https://host:018787']:
            with self.subTest(value=value):
                self.assertNotEqual(self.call('install_init',dict(self.env,wizard_access_origin=value)).returncode,0)
        for value in ['0.0.0.0:18788','203.0.113.2:18788','host:18788']:
            self.assertNotEqual(self.call('install_init',dict(self.env,wizard_remote_listen=value)).returncode,0)
        self.assertEqual(self.call('install_init',dict(self.env,wizard_remote_listen='127.0.0.1:18788')).returncode,0)

if __name__=='__main__': unittest.main()
