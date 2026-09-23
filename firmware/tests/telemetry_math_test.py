"""Compile and execute the firmware's actual interval helper on the host."""

import os
import pathlib
import shlex
import shutil
import subprocess
import tempfile

ROOT = pathlib.Path(__file__).resolve().parents[2]
compiler_text = os.environ.get("CC") or shutil.which("cc") or shutil.which("clang")
if not compiler_text:
    raise SystemExit("A host C compiler is required; set CC to clang or cc")
compiler = shlex.split(compiler_text)
with tempfile.TemporaryDirectory(prefix="uart2llm-telemetry-tests-") as output:
    binary = pathlib.Path(output) / "telemetry_math_harness"
    subprocess.run(
        compiler + ["-std=c11", str(ROOT / "firmware/tests/telemetry_math_harness.c"),
                    str(ROOT / "firmware/main/telemetry_math.c"), "-o", str(binary)],
        check=True,
        cwd=output,
    )
    subprocess.run([str(binary)], check=True, cwd=output)
print("firmware telemetry interval helper checks passed")
