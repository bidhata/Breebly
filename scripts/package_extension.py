"""Package one source tree for unpacked Chrome, Chrome Web Store and Firefox."""
import json
import sys
from pathlib import Path
from tempfile import TemporaryDirectory
from zipfile import ZIP_DEFLATED, ZipFile


def package_extension(source, dist):
    if dist.resolve().is_relative_to(source.resolve()):
        raise ValueError('The output directory must be outside the extension source directory')
    manifests = {f'manifest_{browser}.json' for browser in ('chrome', 'firefox')}
    excluded = manifests | {'manifest.json'}
    files = [p for p in sorted(source.rglob('*')) if p.is_file() and p.relative_to(source).as_posix() not in excluded]
    dist.mkdir(parents=True, exist_ok=True)
    # Build the whole set before publishing any archive. Rename each complete file on the same filesystem.
    with TemporaryDirectory(dir=dist) as work:
        for target in ('chrome', 'chrome-store', 'firefox'):
            manifest = (source / f'manifest_{target.split("-")[0]}.json').read_bytes()
            if target == 'chrome-store':
                data = json.loads(manifest)
                data.pop('key', None)
                manifest = (json.dumps(data, indent=2, ensure_ascii=False) + '\n').encode()
            with ZipFile(Path(work) / f'extension-{target}.zip', 'w', compression=ZIP_DEFLATED) as archive:
                archive.writestr('manifest.json', manifest)
                for file in files:
                    archive.write(file, file.relative_to(source))
        for archive in Path(work).iterdir():
            archive.replace(dist / archive.name)


if __name__ == '__main__':
    package_extension(Path('extension'), Path(sys.argv[1]))
