"""Offline bounds checks for Harness Web RPC setup."""
import importlib.util
from pathlib import Path
import unittest
from unittest.mock import patch


spec = importlib.util.spec_from_file_location('harness_support', Path(__file__).with_name('harness_support.py'))
support = importlib.util.module_from_spec(spec)
spec.loader.exec_module(support)


class HarnessBaseTests(unittest.TestCase):
    def test_rejects_non_loopback_before_loading_cookies(self):
        with patch.object(support.http.cookiejar.MozillaCookieJar, 'load') as load:
            for value in ('https://127.0.0.1:3080', 'http://example.com:3080',
                          'http://127.0.0.1', 'http://127.0.0.1:3080/path'):
                with self.subTest(value=value), self.assertRaises(ValueError):
                    support.Harness(value)
            load.assert_not_called()

    def test_accepts_explicit_loopback_port(self):
        with patch.object(support.http.cookiejar.MozillaCookieJar, 'load'):
            self.assertEqual(support.Harness('http://127.0.0.1:3080').base,
                             'http://127.0.0.1:3080')


if __name__ == '__main__':
    unittest.main()
