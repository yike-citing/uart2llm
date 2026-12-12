import unittest

from source_manifest import ROOT, source_files


class SourceManifestTest(unittest.TestCase):
    def test_firmware_build_profiles_are_exported(self):
        exported = {path.relative_to(ROOT).as_posix() for path in source_files()}
        expected = {
            "firmware/sdkconfig.defaults",
            "firmware/sdkconfig.usb-validation",
            "firmware/sdkconfig.cellular-ppp-native-usb",
            "firmware/sdkconfig.cellular-rndis-uart",
            "internal/espflash/assets/esp32s3-universal.tar.gz",
        }
        self.assertEqual(set(), expected - exported)

    def test_local_archive_is_excluded(self):
        exported = {path.relative_to(ROOT).as_posix() for path in source_files()}
        leaked = [path for path in exported if path.startswith("web/archive/") or "/archive/" in path]
        self.assertEqual([], leaked)


if __name__ == "__main__":
    unittest.main()
