#!/usr/bin/env python3
"""Prepare explicitly approved public wheels; never execute package code."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import ssl
import stat
import sys
import secrets
import signal
from contextlib import contextmanager
import urllib.parse
import urllib.request

LIMIT = 64 * 1024 * 1024


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args, **kwargs):
        raise ValueError('artifact redirects are refused')


def entries(raw):
    if len(raw) > 1024 * 1024:
        raise ValueError('lock exceeds 1 MiB')
    def unique(pairs):
        value = {}
        for key, item in pairs:
            if key in value:
                raise ValueError('duplicate lock field')
            value[key] = item
        return value
    lock = json.loads(raw, object_pairs_hook=unique)
    if not isinstance(lock, dict) or set(lock) != {'version', 'wheels'} or type(lock['version']) is not int or lock['version'] != 1:
        raise ValueError('unsupported lock schema')
    wheels = lock['wheels']
    if not isinstance(wheels, list) or not 1 <= len(wheels) <= 64:
        raise ValueError('lock must contain 1–64 wheels')
    seen = set()
    for wheel in wheels:
        if not isinstance(wheel, dict) or set(wheel) != {'filename', 'url', 'sha256'}:
            raise ValueError('unknown wheel fields')
        name, url, digest = wheel['filename'], wheel['url'], wheel['sha256']
        if not isinstance(name, str) or not re.fullmatch(r'[A-Za-z0-9_][A-Za-z0-9_.+-]*\.whl', name):
            raise ValueError('only wheel filenames are supported')
        if name in seen or not isinstance(digest, str) or not re.fullmatch('[a-f0-9]{64}', digest):
            raise ValueError('duplicate filename or invalid SHA256')
        seen.add(name)
        if not isinstance(url, str) or any(ord(c) < 33 or ord(c) > 126 for c in url):
            raise ValueError('invalid artifact URL')
        parsed = urllib.parse.urlsplit(url)
        if (parsed.scheme != 'https' or parsed.netloc != 'files.pythonhosted.org'
                or parsed.query or parsed.fragment or not parsed.path.startswith('/packages/')
                or parsed.path.rsplit('/', 1)[-1] != name or '%' in parsed.path
                or any(part in ('.', '..') for part in parsed.path.split('/'))):
            raise ValueError('only canonical public PyPI wheel URLs are supported')
    return wheels


@contextmanager
def deadline(seconds):
    """Bound DNS, TLS and slow response streams in this standalone Unix CLI."""
    def expired(signum, frame):
        raise TimeoutError('dependency preparation deadline exceeded')
    previous = signal.signal(signal.SIGALRM, expired)
    old_timer = signal.setitimer(signal.ITIMER_REAL, seconds)
    try:
        yield
    finally:
        signal.setitimer(signal.ITIMER_REAL, *old_timer)
        signal.signal(signal.SIGALRM, previous)


def private_parent(destination):
    path = Path(destination).absolute()
    fd = os.open('/', os.O_RDONLY | os.O_DIRECTORY)
    try:
        for part in path.parts[1:]:
            if part in ('.', '..'):
                raise ValueError('parent traversal is refused')
            child = os.open(part, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=fd)
            os.close(fd)
            fd = child
        info = os.fstat(fd)
        if info.st_uid != os.getuid() or info.st_mode & 0o022:
            raise ValueError('destination must be owner-controlled and not group/world writable')
        return fd
    except BaseException:
        os.close(fd)
        raise


def prepare(raw, destination, fetch=None):
    wheels = entries(raw)
    if fetch is None:
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect(),
                                            urllib.request.HTTPSHandler(context=ssl.create_default_context()))
        fetch = lambda url: opener.open(url, timeout=15)
    parent = private_parent(destination)
    name = 'saint-wheels-' + secrets.token_hex(16)
    directory = Path(destination) / name
    child = None
    created = []
    try:
        os.mkdir(name, 0o700, dir_fd=parent)
        child = os.open(name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=parent)
        def output(filename):
            fd = os.open(filename, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW,
                         0o600, dir_fd=child)
            created.append(filename)
            return os.fdopen(fd, 'wb')
        total = 0
        with deadline(120):
            for wheel in wheels:
                digest = hashlib.sha256()
                with fetch(wheel['url']) as response, output(wheel['filename']) as target:
                    count = 0
                    while chunk := response.read(65536):
                        count += len(chunk)
                        total += len(chunk)
                        if count > LIMIT or total > 256 * 1024 * 1024:
                            raise ValueError('artifact size limit exceeded')
                        digest.update(chunk)
                        target.write(chunk)
                if digest.hexdigest() != wheel['sha256']:
                    raise ValueError('artifact SHA256 mismatch')
        with output('lock.json') as target:
            target.write(raw)
        # Do not publish a path whose parent or child was replaced during fetch.
        check = private_parent(destination)
        try:
            if (os.fstat(check).st_dev, os.fstat(check).st_ino) != (os.fstat(parent).st_dev, os.fstat(parent).st_ino):
                raise ValueError('destination changed during preparation')
            actual = os.stat(name, dir_fd=check, follow_symlinks=False)
            expected = os.fstat(child)
            if (actual.st_dev, actual.st_ino) != (expected.st_dev, expected.st_ino):
                raise ValueError('artifact directory changed during preparation')
        finally:
            os.close(check)
        return directory
    except BaseException:
        if child is not None:
            for filename in created:
                os.unlink(filename, dir_fd=child)
            # Never remove a replacement entry at the original name.
            actual = os.stat(name, dir_fd=parent, follow_symlinks=False)
            expected = os.fstat(child)
            if (actual.st_dev, actual.st_ino) == (expected.st_dev, expected.st_ino):
                os.rmdir(name, dir_fd=parent)
        raise
    finally:
        if child is not None:
            os.close(child)
        os.close(parent)


def read_lock(path):
    fd = os.open(path, os.O_RDONLY | os.O_NONBLOCK | os.O_NOFOLLOW)
    with os.fdopen(fd, 'rb') as source:
        if not stat.S_ISREG(os.fstat(source.fileno()).st_mode):
            raise ValueError('lock must be a regular file')
        raw = source.read(1024 * 1024 + 1)
    if len(raw) > 1024 * 1024:
        raise ValueError('lock exceeds 1 MiB')
    return raw


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('lock')
    parser.add_argument('destination', help='host-owned parent outside guest mounts')
    parser.add_argument('--approve-public-downloads', action='store_true', required=True,
                        help='authorize downloading the exact locked public wheels')
    args = parser.parse_args()
    try:
        raw = read_lock(args.lock)
    except (OSError, ValueError):
        print('dependency preparation refused: lock must be a regular, non-symlink file of at most 1 MiB', file=sys.stderr)
        return 2
    try:
        print(prepare(raw, args.destination))
    except (OSError, ValueError, TypeError, KeyError, TimeoutError):
        # Do not echo paths, arbitrary malformed lock values or network errors.
        print('dependency preparation refused: check lock schema, approved URLs, hashes, destination permissions and transfer limits', file=sys.stderr)
        return 2
    return 0


if __name__ == '__main__':
    sys.exit(main())
