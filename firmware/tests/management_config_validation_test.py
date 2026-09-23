#!/usr/bin/env python3
"""Compile the production config validation and NVS migration branch on the host."""

import os
import pathlib
import shutil
import subprocess
import sys
import tempfile


ROOT = pathlib.Path(__file__).resolve().parents[2]
SOURCE = ROOT / "firmware/main/management.c"
HARNESS = ROOT / "firmware/tests/management_config_harness.c"


def section(source: str, start: str, end: str) -> str:
    assert source.count(start) == 1, f"expected one {start!r}"
    return source.split(start, 1)[1].split(end, 1)[0]


def main() -> int:
    if os.name == "nt":
        drive = ROOT.drive.rstrip(":").lower()
        wsl_root = f"/mnt/{drive}{ROOT.as_posix()[2:]}"
        return subprocess.call(["wsl", "python3", f"{wsl_root}/firmware/tests/management_config_validation_test.py"])

    compiler = shutil.which("cc")
    if not compiler:
        raise SystemExit("A C11 host compiler named 'cc' is required")
    source = SOURCE.read_text(encoding="utf-8")
    definitions = "typedef struct {" + source.split("typedef struct {", 1)[1].split(
        "static cJSON *desired", 1
    )[0]
    functions = "static cJSON *defaults(void) {" + section(
        source, "static cJSON *defaults(void) {", "int u2_config_int"
    )
    functions += "static const char *validate(cJSON *o) {" + section(
        source, "static const char *validate(cJSON *o) {", "static cJSON *config_get"
    )
    functions += "static cJSON *merge_with_defaults(cJSON *source) {" + section(
        source, "static cJSON *merge_with_defaults(cJSON *source) {", "static void rollback"
    )
    load = "    cJSON *v = cJSON_GetObjectItemCaseSensitive(doc, \"values\")," + section(
        source,
        '            cJSON *v = cJSON_GetObjectItemCaseSensitive(doc, "values"),',
        "            cJSON_Delete(doc);",
    ) + "            cJSON_Delete(doc);\n"
    production = (
        definitions
        + "static cJSON *persisted;\nstatic int revision = 1;\n"
        + functions
        + "static void load_active(cJSON *doc) {\n"
        + load
        + "}\n"
    )
    harness = HARNESS.read_text(encoding="utf-8")
    assert harness.count("/* PRODUCTION_CONFIG */") == 1
    generated = harness.replace("/* PRODUCTION_CONFIG */", production)
    with tempfile.TemporaryDirectory(prefix="uart2llm-config-tests-") as output:
        source_file = pathlib.Path(output) / "config_test.c"
        binary = pathlib.Path(output) / "config_test"
        source_file.write_text(generated, encoding="utf-8")
        subprocess.run([compiler, "-std=c11", "-Wall", "-Wextra", "-Werror",
                        "-Wno-sign-compare",
                        str(source_file), "-o", str(binary)], check=True)
        subprocess.run([str(binary)], check=True)
    return 0


if __name__ == "__main__":
    sys.exit(main())
