#!/usr/bin/env python3
import gzip
import hashlib
import io
import pathlib
import re
import sys
import tarfile

EPOCH = 0


def normalized_archive(payload: bytes, replacements: dict[str, bytes] | None = None) -> bytes:
    replacements = replacements or {}
    source = io.BytesIO(payload)
    output = io.BytesIO()
    with tarfile.open(fileobj=source, mode="r:*") as reader:
        members = sorted(reader.getmembers(), key=lambda member: (member.name != "app.tgz", member.name))
        with gzip.GzipFile(filename="", mode="wb", fileobj=output, compresslevel=9, mtime=EPOCH) as compressed:
            with tarfile.open(fileobj=compressed, mode="w", format=tarfile.GNU_FORMAT) as writer:
                for member in members:
                    info = tarfile.TarInfo(member.name)
                    info.mode = member.mode
                    info.uid = 0
                    info.gid = 0
                    info.uname = "root"
                    info.gname = "root"
                    info.mtime = EPOCH
                    info.type = member.type
                    info.linkname = member.linkname
                    info.devmajor = member.devmajor
                    info.devminor = member.devminor
                    if member.isfile():
                        data = replacements.get(member.name)
                        if data is None:
                            extracted = reader.extractfile(member)
                            if extracted is None:
                                raise RuntimeError(f"cannot read {member.name}")
                            data = extracted.read()
                        info.size = len(data)
                        writer.addfile(info, io.BytesIO(data))
                    else:
                        info.size = 0
                        writer.addfile(info)
    return output.getvalue()


def normalize(path: pathlib.Path) -> None:
    outer = path.read_bytes()
    with tarfile.open(fileobj=io.BytesIO(outer), mode="r:*") as reader:
        app_member = reader.getmember("app.tgz")
        extracted = reader.extractfile(app_member)
        if extracted is None:
            raise RuntimeError("app.tgz is not readable")
        app = normalized_archive(extracted.read())
        manifest_member = reader.getmember("manifest")
        manifest_file = reader.extractfile(manifest_member)
        if manifest_file is None:
            raise RuntimeError("manifest is not readable")
        manifest = manifest_file.read()
    checksum = hashlib.md5(app).hexdigest().encode("ascii")
    manifest, count = re.subn(rb"(?m)^checksum[^\n]*$", b"checksum = " + checksum, manifest)
    if count != 1:
        raise RuntimeError("manifest checksum field missing or duplicated")
    normalized = normalized_archive(outer, {"app.tgz": app, "manifest": manifest})
    temporary = path.with_suffix(path.suffix + ".tmp")
    temporary.write_bytes(normalized)
    temporary.chmod(0o644)
    temporary.replace(path)


if __name__ == "__main__":
    if len(sys.argv) != 2:
        raise SystemExit("usage: normalize_fpk.py <package.fpk>")
    normalize(pathlib.Path(sys.argv[1]))
