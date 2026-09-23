"""Use the installed Harness's normal authenticated Web RPC (no auth bypass)."""
import http.cookiejar
import json
import os
from pathlib import Path
import re
import urllib.parse
import urllib.request
import uuid


class Harness:
    def __init__(self, base='http://127.0.0.1:3080', cookie_path=None):
        self.base = base.rstrip('/')
        target = urllib.parse.urlsplit(self.base)
        if (target.scheme != 'http' or target.hostname not in ('127.0.0.1', 'localhost')
                or target.port is None or target.path.rstrip('/') or target.query or target.fragment
                or target.username or target.password):
            raise ValueError('Harness base must be loopback HTTP with an explicit port')
        self.private = Path(os.environ['LOCALAPPDATA']) / 'uart2llm/harness-validation'
        cookie_path = Path(cookie_path) if cookie_path else self.private / 'cookies.txt'
        self.cookies = http.cookiejar.MozillaCookieJar(str(cookie_path))
        self.cookies.load(ignore_discard=True, ignore_expires=True)
        self.opener = urllib.request.build_opener(
            urllib.request.ProxyHandler({}), urllib.request.HTTPCookieProcessor(self.cookies))

    def rpc(self, method, **args):
        envelope = {'type': 'client-request', 'rpcId': str(uuid.uuid4()),
                    'method': method, 'payload': {'args': args}}
        request = urllib.request.Request(self.base + '/api/' + method,
            data=json.dumps(envelope).encode(), headers={
                'Content-Type': 'application/json', 'Origin': self.base})
        with self.opener.open(request, timeout=120) as response:
            reply = json.load(response)
        result = reply.get('result', {})
        if not result.get('ok'):
            # The caller must redact any server-supplied details before publishing.
            raise RuntimeError(json.dumps(result.get('error', reply), ensure_ascii=False))
        return result.get('value')
