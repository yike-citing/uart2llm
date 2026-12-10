"""Package compiled ESP32-S3 firmware into a deterministic compressed tarball for Go embed."""
import argparse
import gzip
import hashlib
import io
import json
from pathlib import Path
import tarfile
import zipfile

ROOT = Path(__file__).resolve().parent.parent
DEFAULT_OUT = ROOT / "internal/espflash/assets/esp32s3-universal.tar.gz"


def read_from_build(build_dir: Path) -> dict[str, bytes]:
    files = {}
    for rel in (
        "flasher_args.json",
        "bootloader/bootloader.bin",
        "partition_table/partition-table.bin",
        "ota_data_initial.bin",
        "uart2llm.bin",
    ):
        p = build_dir / rel
        if not p.is_file():
            raise SystemExit(f"Missing firmware build artifact: {p}")
        files[rel] = p.read_bytes()
    return files


def read_from_zip(zip_path: Path) -> dict[str, bytes]:
    wanted = {
        "flasher_args.json",
        "bootloader/bootloader.bin",
        "partition_table/partition-table.bin",
        "ota_data_initial.bin",
        "uart2llm.bin",
    }
    files = {}
    with zipfile.ZipFile(zip_path) as z:
        for name in wanted:
            files[name] = z.read(name)
    return files


def build_tar_gz(files: dict[str, bytes], version: str, out_path: Path) -> None:
    manifest = {
        "version": version,
        "transport": "universal",
        "chip": "esp32s3",
        "sha256": {name: hashlib.sha256(data).hexdigest() for name, data in sorted(files.items())},
    }
    all_entries = dict(files)
    all_entries["manifest.json"] = (json.dumps(manifest, indent=2, sort_keys=True) + "\n").encode("utf-8")

    tar_buf = io.BytesIO()
    with tarfile.open(fileobj=tar_buf, mode="w", format=tarfile.USTAR_FORMAT) as tf:
        for name, data in sorted(all_entries.items()):
            info = tarfile.TarInfo(name=name)
            info.size = len(data)
            info.mode = 0o644
            info.mtime = 0
            info.uid = 0
            info.gid = 0
            info.uname = ""
            info.gname = ""
            tf.addfile(info, io.BytesIO(data))

    out_path.parent.mkdir(parents=True, exist_ok=True)
    gz_buf = io.BytesIO()
    with gzip.GzipFile(filename="", mode="wb", compresslevel=9, fileobj=gz_buf, mtime=0) as gz:
        gz.write(tar_buf.getvalue())
    out_path.write_bytes(gz_buf.getvalue())
    print(f"Embedded firmware wrote {out_path} ({out_path.stat().st_size} bytes, version={version})")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    src = parser.add_mutually_exclusive_group(required=True)
    src.add_argument("--build-dir", type=Path, help="ESP-IDF build directory (e.g. firmware/build)")
    src.add_argument("--from-zip", type=Path, help="Packaged firmware archive (e.g. uart2llm-firmware-uart.zip)")
    parser.add_argument("--version", required=True, help="Firmware version string")
    parser.add_argument("--out", type=Path, default=DEFAULT_OUT, help="Output .tar.gz path")
    args = parser.parse_args()

    files = read_from_build(args.build_dir) if args.build_dir else read_from_zip(args.from_zip)
    build_tar_gz(files, args.version, args.out)


if __name__ == "__main__":
    main()
