"""Opt-in isolated provider/catalog/generation review for a running UART2LLM.

The candidate process must already be running with ``UART2LLM_DATA_DIR`` set to
the supplied isolated fixture. This helper never starts or stops a process and
refuses the normal data directory. It uses the loopback browser session for
admin calls, reads the existing upstream key into memory through CredReadW,
and writes only redacted results to ``.local/dashboard-review``.
"""

from __future__ import annotations

import argparse
import ctypes
import ctypes.wintypes as wintypes
import json
import os
from pathlib import Path
import secrets
import sys
import time
from urllib.parse import urlsplit
import urllib.error
import urllib.request
import uuid


ADMIN_PORT = 18766
API_PORT = 18765
REPORT = Path('.local/dashboard-review/provider-live-review.json')
ACTIVE_REPORT = None


def write_report(report: dict) -> None:
    REPORT.parent.mkdir(parents=True, exist_ok=True)
    REPORT.write_text(json.dumps(report, indent=2, sort_keys=True) + '\n', encoding='utf-8')


def _split_listener(value: str) -> tuple[str, int]:
    try:
        if value.startswith('['):
            host, port = value[1:].split(']:', 1)
        else:
            host, port = value.rsplit(':', 1)
        return host.lower(), int(port)
    except ValueError:
        return '', 0


class CREDENTIAL(ctypes.Structure):
    _fields_ = [
        ('Flags', wintypes.DWORD), ('Type', wintypes.DWORD),
        ('TargetName', wintypes.LPWSTR), ('Comment', wintypes.LPWSTR),
        ('LastWritten', wintypes.FILETIME), ('BlobSize', wintypes.DWORD),
        ('Blob', ctypes.POINTER(ctypes.c_ubyte)), ('Persist', wintypes.DWORD),
        ('AttributeCount', wintypes.DWORD), ('Attributes', ctypes.c_void_p),
        ('TargetAlias', wintypes.LPWSTR), ('UserName', wintypes.LPWSTR),
    ]


def read_windows_credential(name: str) -> str:
    if os.name != 'nt':
        raise RuntimeError('provider live review must run on Windows')
    advapi = ctypes.WinDLL('advapi32', use_last_error=True)
    read = advapi.CredReadW
    read.argtypes = [wintypes.LPCWSTR, wintypes.DWORD, wintypes.DWORD, ctypes.POINTER(ctypes.c_void_p)]
    read.restype = wintypes.BOOL
    free = advapi.CredFree
    free.argtypes = [ctypes.c_void_p]
    free.restype = wintypes.BOOL
    ptr = ctypes.c_void_p()
    if not read('uart2llm/' + name, 1, 0, ctypes.byref(ptr)):
        code = ctypes.get_last_error()
        raise RuntimeError(f'CredRead failed ({code})')
    try:
        credential = ctypes.cast(ptr, ctypes.POINTER(CREDENTIAL)).contents
        raw = ctypes.string_at(credential.Blob, credential.BlobSize)
        return raw.decode('utf-8')
    finally:
        free(ptr)


def delete_windows_credential(name: str) -> None:
    if os.name != 'nt':
        raise RuntimeError('credential cleanup must run on Windows')
    if not name.startswith('provider-deepseek_review_'):
        raise RuntimeError('cleanup is restricted to generated review provider references')
    advapi = ctypes.WinDLL('advapi32', use_last_error=True)
    delete = advapi.CredDeleteW
    delete.argtypes = [wintypes.LPCWSTR, wintypes.DWORD, wintypes.DWORD]
    delete.restype = wintypes.BOOL
    if not delete('uart2llm/' + name, 1, 0):
        code = ctypes.get_last_error()
        if code != 1168:
            raise RuntimeError(f'CredDelete failed ({code})')


class AdminClient:
    def __init__(self, base: str):
        self.base = base.rstrip('/')
        parsed = urlsplit(self.base)
        self.origin = f'{parsed.scheme}://{parsed.netloc}'
        self.jar = urllib.request.HTTPCookieProcessor()
        self.opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), self.jar)

    def call(self, method: str, path: str, payload=None):
        data = None if payload is None else json.dumps(payload).encode()
        request = urllib.request.Request(self.base + path, data=data, method=method)
        request.add_header('Accept', 'application/json')
        request.add_header('Origin', self.origin)
        request.add_header('Sec-Fetch-Site', 'same-origin')
        if data is not None:
            request.add_header('Content-Type', 'application/json')
        try:
            with self.opener.open(request, timeout=30) as response:
                body = response.read()
                return response.status, json.loads(body) if body else {}
        except urllib.error.HTTPError as error:
            error.close()
            raise RuntimeError(f'{method} {path} returned HTTP {error.code}') from error


def api_json(url: str, token: str, payload: dict) -> tuple[int, bytes]:
    request = urllib.request.Request(url, data=json.dumps(payload).encode(), method='POST')
    request.add_header('Authorization', 'Bearer ' + token)
    request.add_header('Content-Type', 'application/json')
    request.add_header('Accept', 'text/event-stream, application/json')
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    try:
        with opener.open(request, timeout=45) as response:
            return response.status, response.read()
    except urllib.error.HTTPError as error:
        error.close()
        raise RuntimeError(f'gateway generation returned HTTP {error.code}') from error


def valid_stream(body: bytes) -> bool:
    saw_delta = False
    saw_done = False
    for line in body.decode('utf-8', errors='replace').splitlines():
        if not line.startswith('data:'):
            continue
        data = line[5:].strip()
        if data == '[DONE]':
            saw_done = True
            continue
        try:
            event = json.loads(data)
        except json.JSONDecodeError:
            continue
        if 'error' in event:
            return False
        choices = event.get('choices')
        if isinstance(choices, list) and choices:
            delta = choices[0].get('delta') if isinstance(choices[0], dict) else None
            if isinstance(delta, dict) and any(key in delta for key in ('content', 'reasoning_content', 'tool_calls')):
                saw_delta = True
    return saw_delta and saw_done


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--data-dir', type=Path, required=True, help='isolated UART2LLM_DATA_DIR fixture')
    parser.add_argument('--cleanup-ref', help='delete one generated provider credential and exit')
    args = parser.parse_args()
    if args.cleanup_ref:
        delete_windows_credential(args.cleanup_ref)
        print(json.dumps({'credential_deleted': args.cleanup_ref.startswith('provider-deepseek_review_')}))
        return 0
    fixture = args.data_dir.resolve()
    configured = os.environ.get('UART2LLM_DATA_DIR')
    if not configured or Path(configured).resolve() != fixture:
        raise RuntimeError('UART2LLM_DATA_DIR must point to the supplied isolated fixture')
    if not fixture.exists() or not fixture.is_dir():
        raise RuntimeError('isolated data directory does not exist')
    local_app_data = os.environ.get('LOCALAPPDATA')
    normal = Path(local_app_data) / 'uart2llm' if local_app_data else None
    if normal is not None and fixture == normal.resolve():
        raise RuntimeError('refusing the normal UART2LLM data directory')
    roaming = os.environ.get('APPDATA')
    normal_roaming = Path(roaming) / 'uart2llm' if roaming else None
    if normal_roaming is not None and fixture == normal_roaming.resolve():
        raise RuntimeError('refusing the normal roaming UART2LLM data directory')
    admin_origin = f'http://127.0.0.1:{ADMIN_PORT}'
    admin = AdminClient(admin_origin + '/admin/v1')
    api = f'http://127.0.0.1:{API_PORT}/v1/chat/completions'
    report = {'fixture': str(fixture), 'ports': {'api': API_PORT, 'admin': ADMIN_PORT}, 'checks': {}}
    global ACTIVE_REPORT
    ACTIVE_REPORT = report
    upstream_key = read_windows_credential('upstream-key')
    if not upstream_key.strip():
        raise RuntimeError('upstream-key credential is empty')
    suffix = secrets.token_hex(5)
    provider_id = 'deepseek_review_' + suffix
    alias = 'deepseek-review-alias-' + suffix
    report['provider_id'] = provider_id
    report['alias'] = alias
    report['credential_ref'] = 'provider-' + provider_id
    status, _ = admin.call('POST', '/session', {})
    report['checks']['admin_session'] = status == 200
    _, config_snapshot = admin.call('GET', '/config')
    listeners = config_snapshot.get('effective_listeners', {})
    for key, expected in (('api_listen', API_PORT), ('admin_listen', ADMIN_PORT)):
        host, port = _split_listener(listeners.get(key, ''))
        if port != expected or host not in {'127.0.0.1', 'localhost', '::1'}:
            raise RuntimeError(f'{key} is not the isolated loopback listener')
    report['checks']['isolated_listeners'] = True
    _, snapshot = admin.call('GET', '/providers')
    providers = snapshot.get('providers', [])
    mappings = snapshot.get('model_mappings', [])
    revision = snapshot.get('revision')
    provider = {
        'id': provider_id, 'display_name': 'DeepSeek isolated review',
        'base_url': 'https://api.deepseek.com', 'enabled': True, 'priority': 100,
        'timeout_seconds': 45,
    }
    providers.append(provider)
    _, snapshot = admin.call('PUT', '/providers', {'providers': providers, 'model_mappings': mappings, 'revision': revision})
    revision = snapshot.get('revision')
    _, credential_result = admin.call('POST', '/provider-credentials', {'provider_id': provider_id, 'key': upstream_key})
    revision = credential_result.get('revision', revision)
    _, catalog = admin.call('POST', '/provider-models', {'provider_id': provider_id, 'revision': revision})
    discovered = catalog.get('discovered_models', [])
    if not discovered:
        raise RuntimeError('provider catalog returned no models')
    report['checks']['catalog'] = True
    report['discovered_count'] = len(discovered)
    source_model = discovered[0]
    mappings = catalog.get('model_mappings', [])
    selected = next((m for m in mappings if m.get('source_provider') == provider_id and m.get('source_model') == source_model), None)
    if not selected:
        raise RuntimeError('catalog did not create a source mapping')
    selected['downstream_model'] = alias
    selected['enabled'] = True
    disabled = next((m for m in mappings if m.get('source_provider') == provider_id and m.get('source_model') != source_model), None)
    if disabled:
        disabled['enabled'] = False
    _, snapshot = admin.call('PUT', '/model-mappings', {'model_mappings': mappings, 'revision': catalog.get('revision')})
    _, refreshed = admin.call('POST', '/provider-models', {'provider_id': provider_id, 'revision': snapshot.get('revision')})
    refreshed_map = refreshed.get('model_mappings', [])
    kept = next((m for m in refreshed_map if m.get('source_provider') == provider_id and m.get('source_model') == source_model), None)
    report['checks']['alias_preserved'] = bool(kept and kept.get('downstream_model') == alias and kept.get('enabled'))
    if disabled:
        after_disabled = next((m for m in refreshed_map if m.get('source_provider') == provider_id and m.get('source_model') == disabled.get('source_model')), None)
        report['checks']['disabled_preserved'] = bool(after_disabled and not after_disabled.get('enabled'))
    report['checks']['refresh'] = report['checks']['alias_preserved'] and report['checks'].get('disabled_preserved', True)
    _, token_response = admin.call('GET', '/api-token')
    token = token_response.get('token', '')
    if not token:
        raise RuntimeError('local API token unavailable')
    status, body = api_json(api, token, {'model': alias, 'messages': [{'role': 'user', 'content': 'Reply with one word: ok'}], 'stream': True, 'stream_options': {'include_usage': True}, 'max_tokens': 32, 'thinking': {'type': 'disabled'}})
    report['checks']['stream_generation'] = status == 200 and valid_stream(body)
    report['checks']['all'] = all(report['checks'].values())
    report['provider_id'] = provider_id
    report['alias'] = alias
    report['source_model'] = source_model
    report['generated_at_utc'] = time.strftime('%Y-%m-%dT%H:%M:%SZ', time.gmtime())
    write_report(report)
    print(json.dumps(report, sort_keys=True))
    return 0 if report['checks']['all'] else 1


if __name__ == '__main__':
    try:
        raise SystemExit(main())
    except Exception as error:
        if ACTIVE_REPORT is not None:
            ACTIVE_REPORT['error'] = str(error)
            ACTIVE_REPORT['checks']['all'] = False
            write_report(ACTIVE_REPORT)
        print('provider-live-review failed: ' + str(error), file=sys.stderr)
        raise SystemExit(2)
