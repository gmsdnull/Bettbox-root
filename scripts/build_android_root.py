#!/usr/bin/env python3
"""Build the Bettbox App Root payload and optional debug APK."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import struct
import subprocess
import urllib.request
import zipfile

ROOT = Path(__file__).resolve().parents[1]
CORE = ROOT / 'core'
TEMPLATE = ROOT / 'magisk' / 'bettbox'
NDK_VERSION = '28.2.13676358'
CORE_TAGS = 'with_gvisor,with_low_memory'
ROOT_TAGS = 'bettboxd,with_gvisor,no_easytier,no_tailscale,no_zerotier'
ABIS = {
    'x86_64': ('amd64', 'x86_64-linux-android24', 62),
    'arm64-v8a': ('arm64', 'aarch64-linux-android24', 183),
}
DATA = {
    'GeoSite.dat': ('geosite.dat', 'cf3b9cfcfd0654269415f1b83e2254075d9cb55bf74cdac38b2316b8b968cb38'),
    'geoip.metadb': ('geoip.metadb', 'f4a89cba0ad89115d1add2ca87a1bc042c39368ca11f68e224b5af71893d0bf2'),
    'ASN.mmdb': ('GeoLite2-ASN-lite.mmdb', '4a2522fb669b10fac8d0d51ca6ad732097f16aaa3c8b9f59945710ad45e10948'),
    'BundleMRS.7z': ('BundleMRS.7z', '66667e7853d6bd98dd801626a5551153c2f039905163ce1629184b9a6f3573e3'),
    'zash.zip': ('', '21371cd111b6b3d87774f3ea3ddeacdcb0f6aff8690a16d652daa3ea6e3b0145'),
}
NETWORK_SCRIPT = TEMPLATE / 'scripts' / 'network.sh'

def digest(data):
    return hashlib.sha256(data).hexdigest()


def command(*argv, cwd=ROOT, env=None, capture=False):
    return subprocess.run([str(x) for x in argv], cwd=cwd, env=env, check=True,
                          capture_output=capture).stdout


def goenv(clang, abi):
    arch, triple, _ = ABIS[abi]
    return dict(os.environ, GOOS='android', GOARCH=arch, CGO_ENABLED='1',
                CC=f'"{clang}" --target={triple}')


def source_fingerprint():
    base = command('git', 'rev-parse', 'HEAD', capture=True).decode().strip()
    patch = command('git', 'diff', '--binary', 'HEAD', '--', capture=True)
    h = hashlib.sha256(patch)
    untracked = command('git', 'ls-files', '--others', '--exclude-standard', '-z', capture=True)
    for entry in sorted(filter(None, untracked.split(b'\0'))):
        f = ROOT / entry.decode('utf-8')
        if f.is_file():
            h.update(entry + b'\x00' + bytes.fromhex(digest(f.read_bytes())))
    return base, h.hexdigest()


def get_asset(name, fetch):
    filename, expected = DATA[name]
    p = ROOT / 'assets' / 'data' / name
    if p.is_file() and digest(p.read_bytes()) == expected:
        return p
    if p.is_file() or not fetch:
        raise SystemExit(f'{p}: missing or does not match pinned SHA256 {expected}')
    url = f'https://github.com/appshubcc/bett-rules/releases/download/latest/{filename}'
    if name == 'zash.zip':
        url = 'https://github.com/Zephyruso/zashboard/releases/download/v3.29.1/dist-no-fonts.zip'
    with urllib.request.urlopen(url, timeout=120) as response:
        content = response.read(96 << 20)
    if digest(content) != expected:
        raise SystemExit(f'{name}: upstream digest changed; supply the pinned asset instead')
    p.parent.mkdir(parents=True, exist_ok=True)
    p.write_bytes(content)
    return p


def elf(artifact, abi, pie):
    if artifact[:7] != b'\x7fELF\x02\x01\x01' or struct.unpack_from('<HH', artifact, 16) != (3, ABIS[abi][2]):
        raise SystemExit(f'wrong ELF machine or type for {abi}')
    if pie and b'/system/bin/linker64\0' not in artifact:
        raise SystemExit(f'{abi}: expected Android PIE executable with bionic interpreter')


def zip_entry(z, name, data, executable=False):
    entry = zipfile.ZipInfo(name, (2026, 1, 1, 0, 0, 0))
    entry.create_system = 3
    entry.external_attr = (0o100755 if executable else 0o100644) << 16
    z.writestr(entry, data, zipfile.ZIP_DEFLATED, compresslevel=7)


def pack_app_payload(out, binaries, data):
    files = {'scripts/network.sh': NETWORK_SCRIPT.read_bytes().replace(b'\r\n', b'\n')}
    for abi, path in binaries.items():
        files[f'bin/{abi}/bettboxd'] = path.read_bytes()
    for path in data:
        if path.name != 'zash.zip':
            files[f'geodata/{path.name}'] = path.read_bytes()
    files['files.sha256'] = ''.join(
        f'{digest(body)}  {name}\n' for name, body in sorted(files.items())
    ).encode()
    with zipfile.ZipFile(out, 'w') as archive:
        for name, body in sorted(files.items()):
            zip_entry(archive, name, body, name.endswith(('.sh', '/bettboxd')))
    with zipfile.ZipFile(out) as archive:
        if archive.testzip() is not None:
            raise SystemExit('App Root payload ZIP verification failed')
        for entry in archive.read('files.sha256').decode().splitlines():
            checksum, name = entry.split('  ', maxsplit=1)
            if digest(archive.read(name)) != checksum:
                raise SystemExit(f'bad App Root payload member hash: {name}')

def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sdk = os.getenv('ANDROID_HOME') or os.getenv('ANDROID_SDK_ROOT')
    parser.add_argument('--ndk', type=Path, default=Path(sdk) / 'ndk' / NDK_VERSION if sdk else None)
    parser.add_argument('--out', type=Path, default=ROOT / 'dist' / 'app-root')
    parser.add_argument('--fetch-assets', action='store_true', help='download missing data; require pinned hashes')
    parser.add_argument('--apk', action='store_true', help='also build the side-by-side .debug APK')
    args = parser.parse_args()
    if args.ndk is None:
        parser.error('set ANDROID_HOME or pass --ndk')
    prebuilt = args.ndk.resolve() / 'toolchains' / 'llvm' / 'prebuilt'
    executable = 'clang.exe' if os.name == 'nt' else 'clang'
    candidates = list(prebuilt.glob(f'*/bin/{executable}'))
    if len(candidates) != 1:
        parser.error(f'expected one installed NDK clang under {prebuilt}')
    clang = candidates[0]
    data = [get_asset(name, args.fetch_assets) for name in DATA if name != 'zash.zip']
    out = args.out.resolve()
    out.mkdir(parents=True, exist_ok=True)
    version = re.search(r'^version=(.+)$', (TEMPLATE / 'module.prop').read_text(encoding='utf-8'), re.M)[1]
    base, patch_hash = source_fingerprint()
    manifest = {'version': version, 'sourceCommit': base, 'workingTreeSha256': patch_hash,
                'protocolVersion': 1, 'sdk': 36, 'ndk': NDK_VERSION,
                'go': command('go', 'version', capture=True).decode().strip(), 'artifacts': {}}
    results = []
    binaries = {}
    for abi in ABIS:
        native = out / f'bettboxd-{abi}'
        ldflags = (f'-s -w -X main.rootSourceCommit={base} -X main.rootCoreVersion={version} '
                   f'-X github.com/metacubex/mihomo/constant.Version={version} '
                   '-extldflags "-Wl,-z,max-page-size=16384"')
        command('go', 'build', '-mod=readonly', '-trimpath', '-buildvcs=false', '-tags', ROOT_TAGS,
                '-buildmode=pie', '-ldflags', ldflags, '-o', native, '.', cwd=CORE, env=goenv(clang, abi))
        artifact = native.read_bytes()
        elf(artifact, abi, pie=True)
        manifest['artifacts'][abi] = {'file': native.name, 'sha256': digest(artifact)}
        binaries[abi] = native
        results.append(native)
    payload = out / f'bettbox-root-payload-{version}.zip'
    pack_app_payload(payload, binaries, data)
    results.append(payload)
    if args.apk:
        embedded_assets = ROOT / 'build' / 'root-app-assets'
        if embedded_assets.exists():
            shutil.rmtree(embedded_assets)
        embedded_assets.mkdir(parents=True)
        embedded_payload = embedded_assets / 'bettbox-root-payload.zip'
        embedded_metadata = embedded_assets / 'bettbox-root.properties'
        shutil.copyfile(payload, embedded_payload)
        payload_sha256 = digest(payload.read_bytes())
        embedded_metadata.write_text(
            f'version={version}\nsha256={payload_sha256}\nprotocolVersion=1\n',
            encoding='ascii',
        )
        if not sdk:
            parser.error('APK build requires ANDROID_HOME or ANDROID_SDK_ROOT')
        for abi in ABIS:
            # android/core's copyNativeLibs task replaces jniLibs from this
            # directory during preBuild. Generate libmeta there so Gradle
            # cannot delete the freshly built libraries before packaging.
            so = ROOT / 'libclash' / 'android' / abi / 'libmeta.so'
            so.parent.mkdir(parents=True, exist_ok=True)
            command('go', 'build', '-mod=readonly', '-trimpath', '-buildvcs=false', '-tags', CORE_TAGS,
                    '-buildmode=c-shared', '-ldflags', f'-s -w -X github.com/metacubex/mihomo/constant.Version={version} '
                    '-extldflags "-Wl,-z,max-page-size=16384"', '-o', so, '.', cwd=CORE, env=goenv(clang, abi))
            elf(so.read_bytes(), abi, pie=False)
        import tempfile

        flutter = 'flutter.bat' if os.name == 'nt' else 'flutter'
        apk_env = dict(os.environ)
        resource = Path(command(clang, '--print-resource-dir', capture=True).decode().strip())
        sysroot = clang.parent.parent / 'sysroot'
        # The editor plugin may compile additional ABIs even though the
        # delivered Bettbox/VPN core is targeted at the two 64-bit ABIs.
        bindgen_targets = {
            'x86_64-linux-android': ('x86_64-linux-android24', 'x86_64-linux-android'),
            'aarch64-linux-android': ('aarch64-linux-android24', 'aarch64-linux-android'),
            'i686-linux-android': ('i686-linux-android24', 'i686-linux-android'),
            'armv7-linux-androideabi': ('armv7a-linux-androideabi24', 'arm-linux-androideabi'),
        }
        for target, (triple, header_abi) in bindgen_targets.items():
            headers = sysroot / 'usr' / 'include' / header_abi
            apk_env.setdefault(f'BINDGEN_EXTRA_CLANG_ARGS_{target}',
                               f'--target={triple} --sysroot="{sysroot.as_posix()}" '
                               f'-resource-dir="{resource.as_posix()}" '
                               f'-isystem "{(resource / "include").as_posix()}" '
                               f'-isystem "{headers.as_posix()}"')
        # The GNU Rust host can require dlltool for Windows build scripts.
        # NDK LLVM's tool handles this without a separate GNU assembler.
        with tempfile.TemporaryDirectory(prefix='bettbox-build-', dir=os.getenv('PI_SCRATCH_DIR')) as tmp:
            llvm_dlltool = clang.with_name('llvm-dlltool.exe')
            if os.name == 'nt' and shutil.which('dlltool.exe') is None and llvm_dlltool.is_file():
                shutil.copyfile(llvm_dlltool, Path(tmp) / 'dlltool.exe')
                apk_env['PATH'] = tmp + os.pathsep + apk_env['PATH']
            command(flutter, 'pub', 'get', env=apk_env)
            command(flutter, 'build', 'apk', '--debug', '--no-pub', '--target-platform',
                    'android-x64,android-arm64', env=apk_env)
        built_apk = ROOT / 'build/app/outputs/flutter-apk/app-debug.apk'
        with zipfile.ZipFile(built_apk) as z:
            payload_member = 'assets/bettbox-root-payload.zip'
            metadata_member = 'assets/bettbox-root.properties'
            if payload_member not in z.namelist() or metadata_member not in z.namelist():
                raise SystemExit('APK missing the App Root payload')
            if digest(z.read(payload_member)) != payload_sha256:
                raise SystemExit('APK embedded App Root payload hash mismatch')
            for abi in ABIS:
                for library in ('libmeta.so', 'libflutter.so', 'libcode_forge.so'):
                    member = f'lib/{abi}/{library}'
                    if member not in z.namelist():
                        raise SystemExit(f'APK missing {member}; inspect Gradle/Cargo output')
                    elf(z.read(member), abi, pie=False)
        signer = Path(sdk) / 'build-tools' / '36.0.0' / ('apksigner.bat' if os.name == 'nt' else 'apksigner')
        command(signer, 'verify', '--verbose', '--print-certs', built_apk)
        apk = out / f'Bettbox-Android-{version}-app-root-debug.apk'
        shutil.copyfile(built_apk, apk)
        results.append(apk)
    manifest['outputsSha256'] = {p.name: digest(p.read_bytes()) for p in results}
    (out / 'build.json').write_text(json.dumps(manifest, indent=2) + '\n', encoding='utf-8')
    (out / 'SHA256SUMS').write_text(''.join(f'{h}  {n}\n' for n, h in manifest['outputsSha256'].items()), encoding='utf-8')
    print(f'Artifacts and SHA256: {out}')


if __name__ == '__main__':
    main()
