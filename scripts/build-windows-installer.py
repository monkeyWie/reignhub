#!/usr/bin/env python3
"""Package ReignHub Windows bundles into Inno Setup 6 LZMA2 installers.

Uses native ISCC.exe on Windows (including GitHub Actions windows-latest) and
falls back to Docker (amake/innosetup) on macOS/Linux when available.
"""
import argparse
import hashlib
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parent.parent
CLIENT_DIR = ROOT / 'clients/nsgo'
WINDOWS_DIR = ROOT / 'scripts/windows'
DEFAULT_DOCKER_IMAGE = 'amake/innosetup'


def read_config():
    text = (CLIENT_DIR / 'nsgo.yaml').read_text(encoding='utf-8')
    name = re.search(r'^name:\s*(\S+)\s*$', text, re.M).group(1)
    app_id = re.search(r'^id:\s*(\S+)\s*$', text, re.M).group(1)
    version = re.search(r'^version:\s*(\S+)\s*$', text, re.M).group(1)
    build_m = re.search(r'^build_number:\s*(\d+)\s*$', text, re.M)
    build_number = build_m.group(1) if build_m else '0'
    icon_m = re.search(r'^\s+installer_icon:\s*(\S+)\s*$', text, re.M)
    icon = CLIENT_DIR / (icon_m.group(1) if icon_m else 'assets/Setup.ico')
    return name, app_id, version, build_number, icon


def numeric_version(version, build_number):
    m = re.match(r'^(\d+)\.(\d+)\.(\d+)', version)
    if not m:
        raise SystemExit(f'Invalid semantic version for Windows installer: {version!r}')
    major, minor, patch = (min(int(g), 65535) for g in m.groups())
    try:
        build = min(max(int(build_number or '0'), 0), 65535)
    except ValueError:
        build = 0
    return f'{major}.{minor}.{patch}.{build}'


def sha256_file(path):
    h = hashlib.sha256()
    with path.open('rb') as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b''):
            h.update(chunk)
    return h.hexdigest()


def find_iscc():
    env_iscc = os.environ.get('INNO_SETUP_ISCC', '').strip()
    if env_iscc:
        p = Path(env_iscc)
        if p.is_file():
            return str(p)
        raise SystemExit(f'INNO_SETUP_ISCC does not exist: {env_iscc}')
    for candidate in ('ISCC.exe', 'ISCC', 'iscc'):
        found = shutil.which(candidate)
        if found:
            return found
    for pf in (os.environ.get('ProgramFiles(x86)', r'C:\Program Files (x86)'),
               os.environ.get('ProgramFiles', r'C:\Program Files')):
        p = Path(pf) / 'Inno Setup 6/ISCC.exe'
        if p.is_file():
            return str(p)
    return None


def docker_available():
    docker = shutil.which('docker')
    if not docker:
        return None
    res = subprocess.run([docker, 'info'], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    return docker if res.returncode == 0 else None


def write_install_ps1(releases_dir, name, version):
    slug = name.lower()
    content = f"""# Installs {name} from a GitHub release using the Inno Setup installer.
#
#   irm https://github.com/monkeyWie/reignhub/releases/latest/download/install.ps1 | iex
#
# $env:REIGNHUB_VERSION       another release's version, such as 1.2.0 (default: this script's)
# $env:REIGNHUB_DOWNLOAD_URL  where the release's files are instead, such as a mirror

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$repository = 'monkeyWie/reignhub'
$name = '{name}'
$slug = '{slug}'
$version = if ($env:REIGNHUB_VERSION) {{ $env:REIGNHUB_VERSION }} else {{ '{version}' }}
$version = $version -replace '^v', ''
$base = if ($env:REIGNHUB_DOWNLOAD_URL) {{ $env:REIGNHUB_DOWNLOAD_URL }} else {{ "https://github.com/$repository/releases/download/" + 'v' + $version }}

$cpu = if ($env:PROCESSOR_ARCHITEW6432) {{ $env:PROCESSOR_ARCHITEW6432 }} else {{ $env:PROCESSOR_ARCHITECTURE }}
$arch = switch ($cpu) {{
    'AMD64' {{ 'x64' }}
    'ARM64' {{ 'arm64' }}
    default {{ throw "${{name}}: no installer for Windows on $cpu" }}
}}
$asset = "$slug-$version-windows-$arch-setup.exe"

[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

$work = Join-Path ([IO.Path]::GetTempPath()) ("reignhub-" + [IO.Path]::GetRandomFileName())
New-Item -ItemType Directory -Path $work | Out-Null
try {{
    $setup = Join-Path $work $asset
    Write-Host "Downloading $base/$asset"
    try {{
        Invoke-WebRequest -UseBasicParsing -Uri "$base/$asset" -OutFile $setup
        $sum = (Invoke-WebRequest -UseBasicParsing -Uri "$base/$asset.sha256").Content
    }} catch {{
        throw "${{name}}: could not download $asset from $base"
    }}
    if ($sum -is [byte[]]) {{ $sum = [Text.Encoding]::ASCII.GetString($sum) }}
    $expected = ($sum.Trim() -split '\\s+')[0]
    if ((Get-FileHash -Algorithm SHA256 -Path $setup).Hash -ne $expected) {{
        throw "${{name}}: the checksum of $asset does not match"
    }}
    Write-Host "Installing $name $version"
    $process = Start-Process -FilePath $setup -Wait -PassThru -ArgumentList @(
        '/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART')
    if ($process.ExitCode -ne 0) {{
        throw "${{name}}: the installer failed with exit code $($process.ExitCode)"
    }}
}} finally {{
    Remove-Item -Recurse -Force $work -ErrorAction SilentlyContinue
}}
Write-Host "Installed $name $version"
"""
    with (releases_dir / 'install.ps1').open('w', encoding='utf-8', newline='\r\n') as f:
        f.write(content)


def build_installer(iscc, docker, bundle_dir, releases_dir, name, app_id, version, num_version, arch, icon):
    base_name = f'{name.lower()}-{version}-windows-{arch}-setup'
    final_exe = releases_dir / f'{base_name}.exe'
    releases_dir.mkdir(parents=True, exist_ok=True)

    notices = bundle_dir / 'THIRD_PARTY_NOTICES.txt'
    if notices.is_file() and notices.stat().st_size > 2 * 1024 * 1024:
        raise SystemExit(
            f'Unexpectedly large {notices} ({notices.stat().st_size} bytes); '
            'clean stale clients/nsgo/.nsgo/notices-*.go before packaging.'
        )

    if iscc:
        cmd = [
            iscc,
            '/Qp',
            f'/DMyAppName={name}',
            f'/DMyAppId={app_id}',
            f'/DMyAppVersion={version}',
            f'/DMyNumericVersion={num_version}',
            f'/DMyArch={arch}',
            f'/DMySourceDir={bundle_dir}',
            f'/DMyOutputDir={releases_dir}',
            f'/DMyOutputBaseFilename={base_name}',
            f'/DMySetupIcon={icon}',
            str(WINDOWS_DIR / 'reignhub.iss'),
        ]
        subprocess.run(cmd, check=True)
    else:
        image = os.environ.get('INNO_SETUP_DOCKER_IMAGE', DEFAULT_DOCKER_IMAGE)
        with tempfile.TemporaryDirectory(prefix='reignhub-inno-') as tmp:
            stage = Path(tmp)
            shutil.copy2(WINDOWS_DIR / 'reignhub.iss', stage / 'reignhub.iss')
            shutil.copy2(WINDOWS_DIR / 'ChineseSimplified.isl', stage / 'ChineseSimplified.isl')
            shutil.copy2(icon, stage / 'Setup.ico')
            shutil.copytree(bundle_dir, stage / 'payload')
            (stage / 'out').mkdir()
            cmd = [
                docker, 'run', '--rm',
                '-v', f'{stage}:/work',
                image,
                '/Qp',
                f'/DMyAppName={name}',
                f'/DMyAppId={app_id}',
                f'/DMyAppVersion={version}',
                f'/DMyNumericVersion={num_version}',
                f'/DMyArch={arch}',
                '/DMySourceDir=payload',
                '/DMyOutputDir=out',
                f'/DMyOutputBaseFilename={base_name}',
                '/DMySetupIcon=Setup.ico',
                'reignhub.iss',
            ]
            subprocess.run(cmd, check=True)
            built = stage / 'out' / f'{base_name}.exe'
            if not built.is_file():
                raise SystemExit(f'Inno Setup did not produce {built.name}')
            shutil.copy2(built, final_exe)

    if not final_exe.is_file():
        raise SystemExit(f'Expected Inno Setup output not found: {final_exe}')
    digest = sha256_file(final_exe)
    final_exe.with_name(final_exe.name + '.sha256').write_text(f'{digest}  {final_exe.name}\n', encoding='utf-8')
    size_mb = final_exe.stat().st_size / (1024 * 1024)
    print(f'Built Inno Setup installer: {final_exe} ({size_mb:.2f} MiB)', flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', default='dist')
    parser.add_argument('--targets', required=True)
    args = parser.parse_args()

    win_targets = [t.strip() for t in args.targets.split(',') if t.strip().startswith('windows_')]
    if not win_targets:
        return

    name, app_id, cfg_version, cfg_build, icon = read_config()
    version = os.environ.get('REIGNHUB_BUILD_VERSION') or cfg_version
    build_number = os.environ.get('REIGNHUB_BUILD_NUMBER') or cfg_build
    num_version = numeric_version(version, build_number)
    out = Path(args.output).resolve()
    releases_dir = out / 'releases'

    if not icon.is_file():
        raise SystemExit(f'Missing Windows setup icon: {icon}')

    iscc = find_iscc()
    docker = None if iscc else docker_available()
    if not iscc and not docker:
        raise SystemExit(
            'Inno Setup 6 compiler (ISCC.exe) not found and Docker is unavailable. '
            'Install Inno Setup 6 on Windows, start Docker on macOS/Linux, or pass -installers=false.'
        )

    for target in win_targets:
        arch = target.removeprefix('windows_')
        if arch not in ('x64', 'arm64'):
            raise SystemExit(f'Unsupported Windows target for Inno Setup: {target}')
        bundle_dir = out / f'{name}-{version}-{target}'
        if not (bundle_dir / f'{name}.exe').is_file():
            raise SystemExit(f'Expected Windows bundle with {name}.exe at {bundle_dir}')
        build_installer(iscc, docker, bundle_dir, releases_dir, name, app_id, version, num_version, arch, icon)

    write_install_ps1(releases_dir, name, version)


if __name__ == '__main__':
    main()
