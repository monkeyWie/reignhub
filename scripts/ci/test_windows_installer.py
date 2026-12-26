"""Tests for the Inno Setup 6 Windows packaging helper and PE verifier."""
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'scripts'))
import importlib.util

_spec = importlib.util.spec_from_file_location('build_windows_installer', ROOT / 'scripts/build-windows-installer.py')
bwi = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(bwi)


class WindowsInstallerTests(unittest.TestCase):
    def test_numeric_version_clamps_and_strips_prerelease(self):
        self.assertEqual(bwi.numeric_version('1.2.3-rc.10', '42'), '1.2.3.42')
        self.assertEqual(bwi.numeric_version('1.0.0', ''), '1.0.0.0')
        self.assertEqual(bwi.numeric_version('1.0.0-dev.99999', '99999'), '1.0.0.65535')
        with self.assertRaises(SystemExit):
            bwi.numeric_version('not-a-version', '1')

    def test_inno_invocation_outputs_checksum_and_install_ps1(self):
        with tempfile.TemporaryDirectory(prefix='reignhub-inno-test-') as tmp:
            base = Path(tmp)
            out = base / 'dist'
            bundle = out / 'ReignHub-1.2.3-rc.4-windows_x64'
            bundle.mkdir(parents=True)
            (bundle / 'ReignHub.exe').write_bytes(b'MZ' + b'\x00' * 128)
            (bundle / 'ghostty-vt.dll').write_bytes(b'MZ' + b'\x00' * 128)
            (bundle / 'THIRD_PARTY_NOTICES.txt').write_text('notices\n', encoding='utf-8')

            log = base / 'iscc-args.txt'
            fake_iscc = base / 'fake-iscc'
            fake_iscc.write_text(
                f'#!{sys.executable}\n'
                'import pathlib, sys\n'
                f'pathlib.Path({str(log)!r}).write_text("\\n".join(sys.argv[1:]), encoding="utf-8")\n'
                'defs = dict(a[2:].split("=", 1) for a in sys.argv[1:] if a.startswith("/D") and "=" in a)\n'
                'out_dir = pathlib.Path(defs["MyOutputDir"])\n'
                'out_dir.mkdir(parents=True, exist_ok=True)\n'
                'target = out_dir / (defs["MyOutputBaseFilename"] + ".exe")\n'
                'target.write_bytes(b"MZ" + b"Inno Setup Setup Data" + b"x" * 1024)\n',
                encoding='utf-8',
            )
            fake_iscc.chmod(0o700)

            env = {
                **os.environ,
                'INNO_SETUP_ISCC': str(fake_iscc),
                'REIGNHUB_BUILD_VERSION': '1.2.3-rc.4',
                'REIGNHUB_BUILD_NUMBER': '77',
            }
            res = subprocess.run(
                [sys.executable, str(ROOT / 'scripts/build-windows-installer.py'),
                 '--targets', 'windows_x64', '--output', str(out)],
                env=env, capture_output=True, text=True,
            )
            self.assertEqual(res.returncode, 0, res.stderr)

            args = log.read_text(encoding='utf-8').splitlines()
            self.assertIn('/DMyAppVersion=1.2.3-rc.4', args)
            self.assertIn('/DMyNumericVersion=1.2.3.77', args)
            self.assertIn('/DMyArch=x64', args)
            self.assertIn('/DMyOutputBaseFilename=reignhub-1.2.3-rc.4-windows-x64-setup', args)
            self.assertTrue(args[-1].endswith('reignhub.iss'))

            exe = out / 'releases/reignhub-1.2.3-rc.4-windows-x64-setup.exe'
            sha = exe.with_name(exe.name + '.sha256')
            self.assertTrue(exe.is_file())
            self.assertEqual(
                sha.read_text(encoding='utf-8'),
                f'{hashlib.sha256(exe.read_bytes()).hexdigest()}  {exe.name}\n',
            )
            ps1 = (out / 'releases/install.ps1').read_text(encoding='utf-8')
            self.assertIn('/VERYSILENT', ps1)
            self.assertIn('/SUPPRESSMSGBOXES', ps1)
            self.assertIn('/NORESTART', ps1)

    def test_iss_uses_numeric_version_for_windows_version_info(self):
        iss = (ROOT / 'scripts/windows/reignhub.iss').read_text(encoding='utf-8')
        self.assertIn('VersionInfoVersion={#MyNumericVersion}', iss)
        self.assertIn('VersionInfoProductVersion={#MyNumericVersion}', iss)
        self.assertIn('VersionInfoProductTextVersion={#MyAppVersion}', iss)
        self.assertNotIn('VersionInfoProductVersion={#MyAppVersion}', iss)

    def test_rejects_polluted_notices_file(self):
        with tempfile.TemporaryDirectory(prefix='reignhub-inno-bloat-') as tmp:
            base = Path(tmp)
            out = base / 'dist'
            bundle = out / 'ReignHub-1.0.0-windows_x64'
            bundle.mkdir(parents=True)
            (bundle / 'ReignHub.exe').write_bytes(b'MZ' + b'\x00' * 128)
            (bundle / 'THIRD_PARTY_NOTICES.txt').write_bytes(b'x' * (3 * 1024 * 1024))
            fake_iscc = base / 'fake-iscc'
            fake_iscc.write_text('#!/bin/sh\nexit 0\n', encoding='utf-8')
            fake_iscc.chmod(0o700)
            res = subprocess.run(
                [sys.executable, str(ROOT / 'scripts/build-windows-installer.py'),
                 '--targets', 'windows_x64', '--output', str(out)],
                env={**os.environ, 'INNO_SETUP_ISCC': str(fake_iscc), 'REIGNHUB_BUILD_VERSION': '1.0.0'},
                capture_output=True, text=True,
            )
            self.assertNotEqual(res.returncode, 0)
            self.assertIn('THIRD_PARTY_NOTICES.txt', res.stderr)


if __name__ == '__main__':
    unittest.main()
