#!/usr/bin/env python3
"""Build the ReignHub host with NSGo's Android embedding API.

Use the Android SDK to compile the manifest (including service declarations)
and sign with the existing project identity, supplied by CI for releases.
"""
import argparse, hashlib, os, pathlib, re, shutil, subprocess, tempfile, zipfile

root = pathlib.Path(__file__).resolve().parent.parent / 'clients/nsgo'
parser = argparse.ArgumentParser()
parser.add_argument('--output', default='dist')
parser.add_argument('--targets', required=True)
args = parser.parse_args()
out = pathlib.Path(args.output).resolve()
name = re.search(r'^name:\s*(\S+)\s*$', (root/'nsgo.yaml').read_text(), re.M).group(1)
version = os.environ.get('REIGNHUB_BUILD_VERSION', '')
build_number = os.environ.get('REIGNHUB_BUILD_NUMBER', '')
overrides = []
if version:
    overrides += ['-version', version]
if build_number:
    overrides += ['-build-number', build_number]
android = [t for t in args.targets.split(',') if t.startswith('android_')]
if not android:
    raise SystemExit(0)
sdk = pathlib.Path(os.environ.get('ANDROID_HOME', str(pathlib.Path.home()/'Library/Android/sdk')))
# Use the CI toolchain even when a runner also has preview SDKs installed.
jar = sdk/'platforms/android-36/android.jar'
tools = sdk/'build-tools/35.0.0'
if not jar.is_file() or not (tools/'d8').is_file() or not shutil.which('javac'):
    raise SystemExit('Native Android host requires JDK 17+, platforms;android-36 and build-tools;35.0.0 in ANDROID_HOME.')
# The prebuilt classes.jar is refreshed on NSGo releases. Compile its Java
# sources from the same module as the Go executable so both speak the same
# rendering protocol on intermediate revisions too.
nsgo_dir = pathlib.Path(subprocess.check_output(
    ['go', 'list', '-m', '-f', '{{.Dir}}', 'github.com/nsgo-dev/nsgo'], cwd=root, text=True).strip())
runtime_sources = sorted((nsgo_dir/'internal/platform/android/java').rglob('*.java'))
host_sources = sorted((root/'native/android').rglob('*.java'))
for target in android:
    with tempfile.TemporaryDirectory(prefix='reignhub-native-android-') as tmp:
        tmp = pathlib.Path(tmp)
        matches = list(out.glob(f'{name}-{version or "*"}-{target}/{name}.apk'))
        if len(matches) != 1:
            raise SystemExit(f'Expected one {target} APK in {out}, found {len(matches)}')
        apk = matches[0]
        patched = tmp/(name+'.apk')
        # aapt2 supports Android's full manifest schema. The lightweight NSGo
        # encoder intentionally only supports its standalone activity fields.
        manifest = tmp/'AndroidManifest.xml'
        subprocess.run(['go','run','./cmd/android-package','-sdk-manifest',str(manifest),*overrides],cwd=root,check=True)
        res = tmp/'res'
        shutil.copytree(root/'native/android/res', res)
        artwork = res/'drawable-nodpi/launcher_artwork.png'
        artwork.parent.mkdir()
        shutil.copyfile(root/'assets/Icon.png', artwork)
        resources = tmp/'resources.zip'
        subprocess.run([str(tools/'aapt2'),'compile','--dir',str(res),'-o',str(resources)],check=True)
        linked = tmp/'manifest.apk'
        # Compile the host against the resource IDs from this exact APK.
        generated = tmp/'generated'
        subprocess.run([str(tools/'aapt2'),'link','-I',jar,'--manifest',str(manifest),str(resources),
                        '--java',str(generated),'--custom-package','dev.agenthub.ras','-o',str(linked)],check=True)
        classes = tmp/'classes'; classes.mkdir()
        subprocess.run(['javac','-nowarn','--release','17','-classpath',jar,'-d',str(classes),
                        generated/'dev/agenthub/ras/R.java',*map(str,runtime_sources),*map(str,host_sources)],check=True)
        subprocess.run([tools/'d8','--lib',jar,'--min-api','28','--output',str(tmp),
                        *map(str,classes.rglob('*.class'))],check=True)
        unsigned = tmp/'unsigned.apk'
        with zipfile.ZipFile(apk) as old, zipfile.ZipFile(linked) as native, zipfile.ZipFile(unsigned,'w') as dest:
            for entry in old.infolist():
                if entry.filename in ('AndroidManifest.xml','resources.arsc') or entry.filename.startswith(('META-INF/','classes','res/')):
                    continue
                dest.writestr(entry,old.read(entry))
            for entry in native.infolist():
                binary = native.read(entry)
                entry.compress_type = zipfile.ZIP_STORED
                dest.writestr(entry,binary)
            dest.write(tmp/'classes.dex','classes.dex',compress_type=zipfile.ZIP_DEFLATED)
        aligned = tmp/'aligned.apk'
        subprocess.run([str(tools/'zipalign'),'-p','-f','4',str(unsigned),str(aligned)],check=True)
        identity = root/'.nsgo/android/debug.pem'
        key,cert = tmp/'signing-key.der',tmp/'signing-cert.pem'
        subprocess.run(['openssl','pkcs8','-topk8','-nocrypt','-in',str(identity),'-outform','DER','-out',str(key)],check=True)
        subprocess.run(['openssl','x509','-in',str(identity),'-out',str(cert)],check=True)
        key.chmod(0o600)
        subprocess.run([str(tools/'apksigner'),'sign','--key',str(key),'--cert',str(cert),'--out',str(patched),str(aligned)],check=True)
        subprocess.run([str(tools/'apksigner'),'verify',str(patched)],check=True)
        shutil.copy2(patched,apk)
        # NSGo names arm64 => android-arm64, x64 => android-x64 in releases.
        release = list((out/'releases').glob(f'{name.lower()}-{version or "*"}-{target.replace("_","-")}.apk'))
        for dest in release:
            shutil.copy2(patched,dest)
            dest.with_name(dest.name+'.sha256').write_text(hashlib.sha256(dest.read_bytes()).hexdigest()+'  '+dest.name+'\n')
