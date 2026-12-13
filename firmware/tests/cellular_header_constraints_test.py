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
        return subprocess.call(["wsl", "python3", f"{wsl_root}/firmware/tests/cellular_header_constraints_test.py"])

    compiler = shutil.which("cc")
    if not compiler:
        raise SystemExit("A C11 host compiler named 'cc' is required")
    includes = [
        "-I", str(ROOT / "firmware/tests/driver_lifecycle_stubs"),
        "-I", str(ROOT / "firmware/main"),
    ]
    base = [
        "-DCONFIG_U2_USB_VALIDATION=1",
        "-DCONFIG_U2_CELLULAR_UART_PPP_DRIVER=1",
        "-DCONFIG_U2_CELLULAR_UART_WIRED=1",
        "-DCONFIG_U2_CELLULAR_UART_NUM=1",
        "-DCONFIG_U2_CELLULAR_UART_TX=4",
        "-DCONFIG_U2_CELLULAR_UART_RX=5",
        "-DCONFIG_U2_CELLULAR_UART_RTS=6",
        "-DCONFIG_U2_CELLULAR_UART_CTS=7",
        "-DCONFIG_U2_CELLULAR_POWER_ENABLE_GPIO=8",
        "-DCONFIG_U2_CELLULAR_RNDIS_DRIVER=1",
        "-DCONFIG_U2_CELLULAR_USB_HOST_WIRED=1",
        "-DCONFIG_U2_CELLULAR_USB_VBUS_ENABLE_GPIO=9",
    ]
    cases = [
        ("valid", [], True, True),
        ("one-sided-flow", ["-UCONFIG_U2_CELLULAR_UART_CTS", "-DCONFIG_U2_CELLULAR_UART_CTS=-1"], False, True),
        ("power-rts", ["-UCONFIG_U2_CELLULAR_POWER_ENABLE_GPIO", "-DCONFIG_U2_CELLULAR_POWER_ENABLE_GPIO=6"], False, True),
        ("vbus-uart", ["-UCONFIG_U2_CELLULAR_USB_VBUS_ENABLE_GPIO", "-DCONFIG_U2_CELLULAR_USB_VBUS_ENABLE_GPIO=4"], False, True),
        ("console-controller", ["-DCONFIG_ESP_CONSOLE_UART=1", "-DCONFIG_ESP_CONSOLE_UART_NUM=1",
                                "-DCONFIG_ESP_CONSOLE_UART_TX_GPIO=43", "-DCONFIG_ESP_CONSOLE_UART_RX_GPIO=44"], False, True),
        ("console-pin", ["-DCONFIG_ESP_CONSOLE_UART=1", "-DCONFIG_ESP_CONSOLE_UART_NUM=0",
                         "-DCONFIG_ESP_CONSOLE_UART_TX_GPIO=4", "-DCONFIG_ESP_CONSOLE_UART_RX_GPIO=44"], False, True),
        ("boot-gpio0", ["-UCONFIG_U2_CELLULAR_POWER_ENABLE_GPIO", "-DCONFIG_U2_CELLULAR_POWER_ENABLE_GPIO=0"], False, True),
        ("nonexistent-gpio23", ["-UCONFIG_U2_CELLULAR_UART_TX", "-DCONFIG_U2_CELLULAR_UART_TX=23"], False, True),
        ("rndis-power", ["-DCONFIG_U2_CELLULAR_RNDIS_DRIVER=1",
                         "-DCONFIG_U2_CELLULAR_USB_HOST_WIRED=1",
                         "-DCONFIG_U2_CELLULAR_USB_VBUS_ENABLE_GPIO=9",
                         "-DCONFIG_U2_CELLULAR_POWER_ENABLE_GPIO=8",
                         "-DEXPECTED_POWER_GPIO=8"], True, False),
    ]
    with tempfile.TemporaryDirectory(prefix="uart2llm-header-tests-") as output:
        source = pathlib.Path(output) / "constraints.c"
        source.write_text('#include "cellular.h"\n#ifdef EXPECTED_POWER_GPIO\n'
                          '_Static_assert(CONFIG_U2_CELLULAR_POWER_ENABLE_GPIO == EXPECTED_POWER_GPIO, '
                          '"power GPIO changed");\n#endif\nint main(void) { return 0; }\n', encoding="ascii")
        for name, overrides, should_pass, use_base in cases:
            result = subprocess.run(
                [compiler, "-std=c11", "-Werror", *includes,
                 *(base if use_base else []), *overrides,
                 "-fsyntax-only", str(source)],
                stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
            )
            if should_pass != (result.returncode == 0):
                print(result.stderr, file=sys.stderr)
                raise AssertionError(f"{name}: expected pass={should_pass}, got {result.returncode}")
            print(f"cellular header constraint {name}: {'accepted' if should_pass else 'rejected'}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
