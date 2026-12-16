import hashlib
import io
import json
from pathlib import Path
import tempfile
import subprocess
import sys
import zipfile
import os
import time
import unittest
from contextlib import contextmanager
from prepare import entries, prepare, deadline


@contextmanager
def canonical_tempdir(**kwargs):
    # macOS exposes temporary roots through /var -> /private/var. Tests use
    # canonical fixtures; the broker deliberately continues refusing aliases.
    with tempfile.TemporaryDirectory(**kwargs) as root:
        yield Path(root).resolve(strict=True)


class PreparationTests(unittest.TestCase):
    def lock(self, **changes):
        wheel = dict(filename='demo-1-py3-none-any.whl',
                     url='https://files.pythonhosted.org/packages/aa/demo-1-py3-none-any.whl',
                     sha256=hashlib.sha256(b'wheel').hexdigest())
        wheel.update(changes)
        return json.dumps(dict(version=1, wheels=[wheel])).encode()

    def test_verified_artifacts_only(self):
        with canonical_tempdir() as parent:
            path = prepare(self.lock(), parent, lambda _: io.BytesIO(b'wheel'))
            self.assertEqual((path / 'demo-1-py3-none-any.whl').read_bytes(), b'wheel')
            self.assertEqual(sorted(p.name for p in path.iterdir()), ['demo-1-py3-none-any.whl', 'lock.json'])

    def test_integrity_failure_removes_partial_output(self):
        with canonical_tempdir() as parent:
            with self.assertRaises(ValueError):
                prepare(self.lock(), parent, lambda _: io.BytesIO(b'wrong'))
            self.assertEqual(list(Path(parent).iterdir()), [])

    def test_refuses_unapproved_destinations_before_fetch(self):
        for url in ['http://files.pythonhosted.org/packages/demo.whl',
                    'https://localhost/packages/demo.whl',
                    'https://files.pythonhosted.org:443/packages/demo.whl',
                    'https://files.pythonhosted.org/packages/../demo.whl']:
            with self.subTest(url=url), self.assertRaises(ValueError):
                entries(self.lock(url=url))

    def test_refuses_source_archives(self):
        with self.assertRaises(ValueError):
            entries(self.lock(filename='demo.tar.gz'))

    def test_cli_refuses_special_and_oversized_locks(self):
        with canonical_tempdir() as root:
            regular = root / 'regular'
            regular.write_bytes(self.lock())
            symlink = root / 'symlink'
            symlink.symlink_to(regular)
            fifo = root / 'fifo'
            os.mkfifo(fifo)
            oversized = root / 'oversized'
            oversized.write_bytes(b'x' * (1024 * 1024 + 1))
            for path in (symlink, fifo, oversized):
                with self.subTest(kind=path.name):
                    result = subprocess.run([sys.executable, str(Path(__file__).with_name('prepare.py')),
                                             str(path), str(root), '--approve-public-downloads'],
                                            capture_output=True, timeout=3)
                    self.assertEqual(result.returncode, 2)
                    self.assertIn(b'lock must be a regular', result.stderr)
                    self.assertNotIn(str(root).encode(), result.stderr)
                    self.assertNotIn(b'Traceback', result.stderr)

    def test_deadline_interrupts_slow_transfer(self):
        with self.assertRaises(TimeoutError), deadline(0.01):
            time.sleep(2)

    def test_canonical_fixture_under_aliased_temp_root(self):
        with canonical_tempdir() as root:
            actual = root / 'actual'
            actual.mkdir(mode=0o700)
            alias = root / 'alias'
            alias.symlink_to(actual, target_is_directory=True)
            with canonical_tempdir(dir=alias) as fixture:
                self.assertEqual(fixture.parent, actual)
                result = prepare(self.lock(), fixture, lambda _: io.BytesIO(b'wheel'))
                self.assertTrue(result.is_dir())

    def test_refuses_symlink_parent(self):
        with canonical_tempdir() as root:
            parent = Path(root) / 'private'
            parent.mkdir(mode=0o700)
            link = Path(root) / 'link'
            link.symlink_to(parent, target_is_directory=True)
            with self.assertRaises(OSError):
                prepare(self.lock(), link, lambda _: io.BytesIO(b'wheel'))

    def test_directory_replacement_cannot_redirect_output(self):
        with canonical_tempdir() as root:
            parent = Path(root) / 'private'
            parent.mkdir(mode=0o700)
            moved = Path(root) / 'moved'
            def fetch(url):
                parent.rename(moved)
                parent.mkdir(mode=0o700)
                return io.BytesIO(b'wheel')
            with self.assertRaises(ValueError):
                prepare(self.lock(), parent, fetch)
            self.assertEqual(list(parent.iterdir()), [])
            self.assertEqual(list(moved.iterdir()), [])

    def test_offline_wheel_install_and_build(self):
        # Package source and metadata are entirely synthetic. Only the test
        # interpreter executes it; the broker never opens a wheel archive.
        archive = io.BytesIO()
        with zipfile.ZipFile(archive, 'w') as wheel:
            wheel.writestr('saintfixture.py', 'def build(): return "built"\n')
            wheel.writestr('demo-1.dist-info/METADATA', 'Metadata-Version: 2.1\nName: demo\nVersion: 1\n')
            wheel.writestr('demo-1.dist-info/WHEEL', 'Wheel-Version: 1.0\nGenerator: fixture\nRoot-Is-Purelib: true\nTag: py3-none-any\n')
            wheel.writestr('demo-1.dist-info/RECORD', '')
        content = archive.getvalue()
        with canonical_tempdir() as root:
            prepared = prepare(self.lock(sha256=hashlib.sha256(content).hexdigest()), root,
                               lambda _: io.BytesIO(content))
            target = Path(root) / 'installed'
            base = [sys.executable, '-m', 'pip', '--isolated', '--disable-pip-version-check',
                    'install', '--no-index', '--no-cache-dir', '--only-binary=:all:',
                    '--find-links', str(prepared), '--target', str(target)]
            result = subprocess.run(base + ['demo==1'], capture_output=True, timeout=30)
            self.assertEqual(result.returncode, 0, result.stderr.decode())
            env = dict(os.environ, PYTHONPATH=str(target))
            subprocess.run([sys.executable, '-c', 'import saintfixture; assert saintfixture.build() == "built"'],
                           env=env, check=True, timeout=10)
            missing = subprocess.run(base + ['undeclared-saint-fixture==1'], capture_output=True, timeout=30)
            self.assertNotEqual(missing.returncode, 0)


if __name__ == '__main__':
    unittest.main()
