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


def pack_from_stage(stage_dir: pathlib.Path, out_path: pathlib.Path) -> None:
    app_root = stage_dir / "app"
    config_root = stage_dir / "config"
    if not app_root.is_dir() or not config_root.is_dir():
        raise RuntimeError("stage directory must contain app/ and config/")

    def build_tar_gz(entries: list[tuple[str, pathlib.Path | None, bytes | None, int]]) -> bytes:
        entries_sorted = sorted(entries, key=lambda item: (item[0] != "app.tgz", item[0]))
        buf = io.BytesIO()
        with gzip.GzipFile(filename="", mode="wb", fileobj=buf, compresslevel=9, mtime=EPOCH) as gz:
            with tarfile.open(fileobj=gz, mode="w", format=tarfile.GNU_FORMAT) as writer:
                for arcname, src_path, raw_bytes, mode in entries_sorted:
                    info = tarfile.TarInfo(arcname)
                    info.uid = 0
                    info.gid = 0
                    info.uname = "root"
                    info.gname = "root"
                    info.mtime = EPOCH
                    info.mode = mode
                    if src_path is not None and src_path.is_dir():
                        info.type = tarfile.DIRTYPE
                        info.size = 0
                        writer.addfile(info)
                    else:
                        data = raw_bytes if raw_bytes is not None else src_path.read_bytes()  # type: ignore[union-attr]
                        info.type = tarfile.REGTYPE
                        info.size = len(data)
                        writer.addfile(info, io.BytesIO(data))
        return buf.getvalue()

    def collect_tree(base: pathlib.Path, prefix: str = "") -> list[tuple[str, pathlib.Path | None, bytes | None, int]]:
        items: list[tuple[str, pathlib.Path | None, bytes | None, int]] = []
        for child in sorted(base.iterdir(), key=lambda p: p.name):
            rel = f"{prefix}{child.name}"
            st_mode = child.stat().st_mode & 0o777
            if child.is_dir():
                items.append((rel, child, None, 0o755))
                items.extend(collect_tree(child, rel + "/"))
            elif child.is_file():
                items.append((rel, child, None, 0o755 if (st_mode & 0o111) else 0o644))
        return items

    app_entries = collect_tree(app_root)
    app_entries.append(("config", config_root, None, 0o755))
    app_entries.extend(collect_tree(config_root, "config/"))
    app_tgz = build_tar_gz(app_entries)
    checksum = hashlib.md5(app_tgz).hexdigest()

    manifest_raw = (stage_dir / "manifest").read_text(encoding="utf-8")
    if re.search(r"(?m)^checksum\s*=", manifest_raw):
        manifest_text = re.sub(r"(?m)^checksum[^\n]*$", f"checksum = {checksum}", manifest_raw)
    else:
        manifest_text = manifest_raw.rstrip("\n") + f"\nchecksum = {checksum}\n"

    outer_entries: list[tuple[str, pathlib.Path | None, bytes | None, int]] = [
        ("app.tgz", None, app_tgz, 0o644),
        ("manifest", None, manifest_text.encode("utf-8"), 0o644),
    ]
    for icon in ("ICON.PNG", "ICON_256.PNG"):
        icon_path = stage_dir / icon
        if icon_path.is_file():
            outer_entries.append((icon, icon_path, None, 0o644))
    for sub in ("cmd", "config", "wizard"):
        sub_dir = stage_dir / sub
        if sub_dir.is_dir():
            outer_entries.append((sub, sub_dir, None, 0o755))
            outer_entries.extend(collect_tree(sub_dir, sub + "/"))

    fpk_bytes = build_tar_gz(outer_entries)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    tmp = out_path.with_suffix(out_path.suffix + ".tmp")
    tmp.write_bytes(fpk_bytes)
    tmp.chmod(0o644)
    tmp.replace(out_path)


if __name__ == "__main__":
    if len(sys.argv) == 4 and sys.argv[1] == "--pack":
        pack_from_stage(pathlib.Path(sys.argv[2]), pathlib.Path(sys.argv[3]))
    elif len(sys.argv) == 2:
        normalize(pathlib.Path(sys.argv[1]))
    else:
        raise SystemExit("usage: normalize_fpk.py <package.fpk> | normalize_fpk.py --pack <stage_dir> <package.fpk>")
