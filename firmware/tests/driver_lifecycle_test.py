#!/usr/bin/env python3
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile


ROOT = pathlib.Path(__file__).resolve().parents[2]


def main() -> int:
    if os.name == "nt":
        drive = ROOT.drive.rstrip(":").lower()
        wsl_root = f"/mnt/{drive}{ROOT.as_posix()[2:]}"
        return subprocess.call(["wsl", "python3", f"{wsl_root}/firmware/tests/driver_lifecycle_test.py"])

    compiler = shutil.which("cc")
    if not compiler:
        raise SystemExit("A C11 host compiler named 'cc' is required")
    include = ROOT / "firmware/tests/driver_lifecycle_stubs"
    main_include = ROOT / "firmware/main"
    common = [compiler, "-std=c11", "-Wall", "-Wextra", "-Werror", "-I", str(include),
              "-I", str(main_include), "-DCONFIG_U2_USB_VALIDATION=1", "-pthread"]
    cases = [
        ("ppp", ["-DCONFIG_U2_CELLULAR_UART_PPP_DRIVER=1",
                 "-DCONFIG_U2_CELLULAR_UART_WIRED=1", "-DCONFIG_U2_CELLULAR_UART_NUM=2",
                 "-DCONFIG_U2_CELLULAR_UART_TX=4", "-DCONFIG_U2_CELLULAR_UART_RX=5",
                 "-DCONFIG_U2_CELLULAR_UART_RTS=6", "-DCONFIG_U2_CELLULAR_UART_CTS=7",
                 "-DCONFIG_U2_CELLULAR_UART_BAUD=115200", "-DCONFIG_U2_CELLULAR_MODEM_TYPE=1"],
         ROOT / "firmware/tests/driver_lifecycle_ppp_test.c",
         ROOT / "firmware/main/cellular_ppp.c"),
        ("rndis", ["-DCONFIG_U2_CELLULAR_RNDIS_DRIVER=1",
                    "-DCONFIG_U2_CELLULAR_USB_HOST_WIRED=1",
                    "-DCONFIG_U2_CELLULAR_USB_VBUS_ENABLE_GPIO=4",
                    "-DCONFIG_U2_CELLULAR_USB_VBUS_ENABLE_LEVEL=1"],
         ROOT / "firmware/tests/driver_lifecycle_rndis_test.c",
         ROOT / "firmware/main/cellular_rndis.c"),
        ("ppp-unwired", ["-DTEST_UNWIRED=1", "-DCONFIG_U2_CELLULAR_UART_PPP_DRIVER=1"],
         ROOT / "firmware/tests/driver_lifecycle_ppp_test.c",
         ROOT / "firmware/main/cellular_ppp.c"),
        ("rndis-unwired", ["-DTEST_UNWIRED=1", "-DCONFIG_U2_CELLULAR_RNDIS_DRIVER=1"],
         ROOT / "firmware/tests/driver_lifecycle_rndis_test.c",
         ROOT / "firmware/main/cellular_rndis.c"),
    ]
    with tempfile.TemporaryDirectory(prefix="uart2llm-driver-tests-") as output:
        for name, defines, test, driver in cases:
            binary = pathlib.Path(output) / name
            subprocess.run(common + defines + [str(test), str(driver), "-o", str(binary)], check=True)
            subprocess.run([str(binary)], check=True)
    return 0


if __name__ == "__main__":
    sys.exit(main())
