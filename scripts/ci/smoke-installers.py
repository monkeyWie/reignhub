#!/usr/bin/env python3
"""Inspect real installer payloads using each platform's packaging tools."""
import argparse
from pathlib import Path
import plistlib
import subprocess
import sys
import tarfile
import tempfile


def output(*args):
    return subprocess.check_output([str(a) for a in args], text=True)


def validate(directory, version, targets, source=None):
    for target in targets.split(','):
        stem = directory / f'reignhub-{version}-{target.replace("_", "-")}'
        if target.startswith('macos_'):
            dmg = stem.with_name(stem.name + '.dmg').resolve()
            subprocess.run(['hdiutil', 'verify', str(dmg)], check=True)
            with tempfile.TemporaryDirectory(prefix='reignhub-dmg-check-') as tmp:
                mount = Path(tmp) / 'volume'
                mount.mkdir()
                subprocess.run(['hdiutil', 'attach', '-readonly', '-nobrowse',
                                '-mountpoint', str(mount), str(dmg)], check=True)
                try:
                    app = mount / 'ReignHub.app'
                    info = plistlib.loads((app / 'Contents/Info.plist').read_bytes())
                    assert info['CFBundleShortVersionString'] == version
                    assert (mount / 'Applications').is_symlink()
                    assert (app / 'Contents/MacOS/ReignHub').is_file()
                    subprocess.run(['codesign', '--verify', '--deep', '--strict', str(app)], check=True)
                finally:
                    subprocess.run(['hdiutil', 'detach', str(mount)], check=True)
        elif target.startswith('windows_'):
            script = Path(__file__).resolve().with_name('check-windows-installer.go')
            setup = str(stem.resolve()) + '-setup.exe'
            cmd = ['go', 'run', str(script)]
            if source is not None:
                bundle = (source / f'ReignHub-{version}-{target}').resolve()
                if bundle.is_dir():
                    cmd += ['-bundle', str(bundle)]
            cmd += [target, setup]
            subprocess.run(cmd, cwd=script.parents[2] / 'clients/nsgo', check=True)
            if sys.platform == 'win32' and target == 'windows_x64':
                # Exercise the real Inno Setup installer and uninstaller silently on Windows.
                with tempfile.TemporaryDirectory(prefix='reignhub-inno-smoke-') as tmp:
                    install_dir = Path(tmp) / 'ReignHub'
                    subprocess.run(
                        [setup, '/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART', '/NOICONS', f'/DIR={install_dir}'],
                        check=True,
                    )
                    try:
                        assert (install_dir / 'ReignHub.exe').is_file(), 'Missing extracted ReignHub.exe'
                        assert (install_dir / 'ghostty-vt.dll').is_file(), 'Missing extracted ghostty-vt.dll'
                        assert (install_dir / 'unins000.exe').is_file(), 'Missing Inno Setup uninstaller'
                        subprocess.run(
                            ['go', 'run', str(script), '-bundle', str(install_dir), target, setup],
                            cwd=script.parents[2] / 'clients/nsgo',
                            check=True,
                        )
                    finally:
                        uninstaller = install_dir / 'unins000.exe'
                        if uninstaller.is_file():
                            subprocess.run(
                                [str(uninstaller), '/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART'],
                                check=True,
                            )
        elif target.startswith('linux_'):
            deb = str(stem) + '.deb'
            arch = 'amd64' if target.endswith('x64') else 'arm64'
            assert output('dpkg-deb', '-f', deb, 'Architecture').strip() == arch
            assert output('dpkg-deb', '-f', deb, 'Package').strip() == 'reignhub'
            assert 'libgtk-4-1' in output('dpkg-deb', '-f', deb, 'Depends')
            listing = output('dpkg-deb', '-c', deb)
            assert './opt/reignhub/ReignHub' in listing or ' opt/reignhub/ReignHub' in listing
            assert 'usr/share/applications/dev.agenthub.nsgo.desktop' in listing
            with tarfile.open(str(stem) + '.pkg.tar.gz') as package:
                names = {n.removeprefix('./') for n in package.getnames()}
                assert '.PKGINFO' in names
                assert 'opt/reignhub/ReignHub' in names
            image = Path(str(stem) + '.AppImage')
            with image.open('rb') as stream:
                header = stream.read(12)
            assert header[:4] == b'\x7fELF' and header[8:11] == b'AI\x02'
        else:
            continue
        print(f'Validated {target} installer payloads', flush=True)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--directory', type=Path, required=True)
    parser.add_argument('--source', type=Path, default=None)
    parser.add_argument('--version', required=True)
    parser.add_argument('--targets', required=True)
    args = parser.parse_args()
    validate(args.directory, args.version, args.targets, args.source)
