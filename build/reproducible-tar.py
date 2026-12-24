#!/usr/bin/env python3
"""Create a deterministic tar.gz archive from dist/<plugin-id>/."""

import gzip
import hashlib
import os
import sys
import tarfile


def add_entry(archive: tarfile.TarFile, name: str, path: str) -> None:
    st = os.lstat(path)
    info = tarfile.TarInfo(name)
    info.mtime = 0
    info.uid = 0
    info.gid = 0
    info.uname = "root"
    info.gname = "root"

    if os.path.islink(path):
        raise SystemExit(f"refusing symlink in bundle: {path}")
    if os.path.isdir(path):
        info.type = tarfile.DIRTYPE
        info.mode = 0o755
        info.size = 0
        archive.addfile(info)
        return
    if not os.path.isfile(path):
        raise SystemExit(f"unsupported file type in bundle: {path}")

    info.type = tarfile.REGTYPE
    info.mode = 0o755 if st.st_mode & 0o111 else 0o644
    info.size = st.st_size
    with open(path, "rb") as src:
        archive.addfile(info, src)


def main() -> None:
    if len(sys.argv) != 4:
        raise SystemExit("usage: reproducible-tar.py <dist dir> <root name> <output>")
    dist_dir, root_name, output = sys.argv[1:]
    root_path = os.path.join(dist_dir, root_name)
    if not os.path.isdir(root_path):
        raise SystemExit(f"missing bundle directory: {root_path}")

    entries: list[tuple[str, str]] = []
    for dirpath, dirnames, filenames in os.walk(root_path):
        dirnames.sort()
        filenames.sort()
        rel_dir = os.path.relpath(dirpath, dist_dir).replace(os.sep, "/")
        entries.append((rel_dir + "/", dirpath))
        for filename in filenames:
            full = os.path.join(dirpath, filename)
            rel = os.path.join(rel_dir, filename).replace(os.sep, "/")
            entries.append((rel, full))
    entries.sort(key=lambda item: item[0])

    with open(output, "wb") as raw:
        with gzip.GzipFile(filename="", mode="wb", fileobj=raw, mtime=0, compresslevel=9) as gz:
            with tarfile.open(fileobj=gz, mode="w", format=tarfile.USTAR_FORMAT) as archive:
                for name, path in entries:
                    add_entry(archive, name, path)

    digest = hashlib.sha256()
    with open(output, "rb") as archive_file:
        for chunk in iter(lambda: archive_file.read(1024 * 1024), b""):
            digest.update(chunk)
    checksum_name = os.path.basename(output) + ".sha256"
    with open(output + ".sha256", "w", encoding="utf-8") as checksum_file:
        checksum_file.write(f"{digest.hexdigest()}  {os.path.basename(output)}\n")


if __name__ == "__main__":
    main()
