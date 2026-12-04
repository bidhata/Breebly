"""Every published archive must describe the current source, independent of prior builds."""
import concurrent.futures
import json
import tempfile
import subprocess
import unittest
from pathlib import Path
from zipfile import ZipFile

from package_extension import package_extension


class TestExtensionPackages(unittest.TestCase):
    def test_rebuilds_use_current_sources_only(self):
        with tempfile.TemporaryDirectory() as work:
            src = Path(work) / 'extension'
            dist = Path(work) / 'dist with spaces'
            src.mkdir()
            for browser in ('chrome', 'firefox'):
                # Minified JSON: dropping a whole line would lose the manifest.
                (src / f'manifest_{browser}.json').write_text(json.dumps({'name': browser, 'key': 'public key'}))
            for names in [('old','b'), ('b',), ('new','a'), ()]:
                for file in src.glob('*.js'):
                    file.unlink()
                for name in names:
                    (src / (name + '.js')).write_text(name)
                with concurrent.futures.ThreadPoolExecutor(2) as pool:
                    list(pool.map(lambda _: package_extension(src, dist), range(2)))
                for target in ('chrome', 'chrome-store', 'firefox'):
                    with ZipFile(dist / f'extension-{target}.zip') as archive:
                        self.assertCountEqual(archive.namelist(), ['manifest.json', *(n+'.js' for n in names)])
                        manifest = json.loads(archive.read('manifest.json'))
                        self.assertEqual(manifest['name'], target.split('-')[0])
                        self.assertEqual('key' in manifest, target != 'chrome-store')
                        for n in names:
                            self.assertEqual(archive.read(n+'.js'), n.encode())

    def test_rejects_destination_inside_input(self):
        with tempfile.TemporaryDirectory() as work:
            source = Path(work)
            for dest in (source, source / 'out'):
                with self.assertRaisesRegex(ValueError, 'outside'):
                    package_extension(source, dest)

    def test_busy_destination_is_untouched_by_all_publication_targets(self):
        with tempfile.TemporaryDirectory() as work:
            dist = Path(work) / 'busy release'
            lock = dist / '.packaging.lock'
            lock.mkdir(parents=True)
            for target in ('package-extension', 'build-all', 'package-setup'):
                result = subprocess.run(['make', target, f'DIST_DIR={dist}'], capture_output=True)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(b'Output busy:', result.stderr)
                self.assertEqual(list(dist.iterdir()), [lock])


if __name__ == '__main__':
    unittest.main()
