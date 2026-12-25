#!/usr/bin/env python3
"""Build standalone Go servers with the same chunked Web console as the Worker."""
import argparse
import json
import os
import re
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / 'scripts/ci'))
from release import checksum, version

TARGETS = tuple((os_name, arch) for os_name in ('linux', 'darwin', 'windows') for arch in ('amd64', 'arm64'))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--version', required=True, type=version)
    parser.add_argument('--output', type=Path, default=ROOT / 'dist/release')
    parser.add_argument('--web-dir', type=Path, help='built assets/chat directory; otherwise build a fresh console')
    parser.add_argument('--targets', default=','.join(f'{o}/{a}' for o, a in TARGETS))
    args = parser.parse_args()
    targets = [tuple(t.split('/')) for t in args.targets.split(',')]
    if any(t not in TARGETS for t in targets) or len(set(targets)) != len(targets):
        parser.error('targets must be unique linux/darwin/windows + amd64/arm64 pairs')
    output = args.output.resolve()
    output.mkdir(parents=True, exist_ok=True)
    if args.web_dir:
        web = args.web_dir.resolve()
    else:
        subprocess.run(['node', 'scripts/platform/build-console.mjs', '--self-hosted'], cwd=ROOT, env={**os.environ, 'VERSION': args.version}, check=True)
        web = ROOT / 'build/self-hosted-assets/assets/chat'
    manifest = json.loads((web / 'nsgo.json').read_text())
    chunks = manifest['wasmChunks']
    if not chunks.get('boot') or not chunks.get('data'):
        raise SystemExit('Expected an NSGo split Web console')
    # Embed only the assets shipped by build-console, never an arbitrary tree.
    modules = [manifest, *chunks['boot'], *chunks.get('lazy', {}).values()]
    allowed = {'index.html', 'nsgo.json', manifest['loader'], manifest['exec'], manifest['worker'],
               'sqlite-worker.mjs', 'wa-sqlite-async.wasm', 'wa-sqlite-LICENSE.txt'}
    allowed.update(m['wasmGzip'] for m in modules)
    allowed.update(d['gzip'] for d in chunks['data'])
    allowed.update(manifest.get('resources', {}).values())
    allowed.update(p.name for p in web.glob('loading.*.css') if re.fullmatch(r'loading\.[0-9a-f]{10}\.css', p.name))
    for name in allowed:
        if not re.fullmatch(r'[a-zA-Z0-9_-]+(?:\.[a-zA-Z0-9_-]+)+', name) or (web / name).is_symlink() or not (web / name).is_file():
            raise SystemExit(f'Missing or unsafe console asset: {name}')
    with tempfile.TemporaryDirectory(prefix='reignhub-server-build-') as temp:
        stage = Path(temp) / 'source'
        stage.mkdir()
        for name in ('go.mod', 'go.sum'):
            shutil.copy2(ROOT / name, stage / name)
        for name in ('internal', 'pkg', 'cmd/reignhub-server'):
            shutil.copytree(ROOT / name, stage / name)
        shutil.copytree(ROOT / 'sdk/qent', stage / 'sdk/qent',
                        ignore=shutil.ignore_patterns('node_modules', 'dist', '.wrangler', '.dev.vars*'))
        assets = stage / 'internal/webui/assets'
        shutil.rmtree(assets)
        assets.mkdir()
        for name in allowed:
            shutil.copy2(web / name, assets / name)
        shutil.copy2(ROOT / 'apps/site/app/icon.png', assets / 'icon.png')
        for os_name, arch in targets:
            name = f'reignhub-server-{args.version}-{os_name}-{arch}'
            bundle = Path(temp) / name
            bundle.mkdir()
            binary = 'reignhub-server' + ('.exe' if os_name == 'windows' else '')
            subprocess.run(['go', 'build', '-trimpath', f'-ldflags=-s -w -X github.com/monkeyWie/reignhub/internal/servercmd.Version={args.version}', '-o', str(bundle / binary), './cmd/reignhub-server'], cwd=stage,
                           env={**os.environ, 'GOWORK': 'off', 'GOOS': os_name, 'GOARCH': arch, 'CGO_ENABLED': '0'}, check=True)
            shutil.copy2(ROOT / 'deploy/service/config.json', bundle / 'config.json')
            archive = output / (name + ('.zip' if os_name == 'windows' else '.tar.gz'))
            if os_name == 'windows':
                with zipfile.ZipFile(archive, 'w', compression=zipfile.ZIP_DEFLATED) as zip_file:
                    for file in bundle.iterdir():
                        zip_file.write(file, arcname=f'{name}/{file.name}')
            else:
                with tarfile.open(archive, 'w:gz') as tar:
                    tar.add(bundle, arcname=name)
            checksum(archive)
            print(f'{archive} ({archive.stat().st_size / 1048576:.1f} MiB)', flush=True)


if __name__ == '__main__':
    main()
