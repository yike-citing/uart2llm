#!/usr/bin/env python3
"""Isolated installed Codex acceptance through the native Responses endpoint.

The runner never reads or changes the user's Codex configuration. It builds a
temporary CODEX_HOME and model catalog, then retains only event metadata and
known synthetic fixture markers in its report.
"""
import argparse
from collections import Counter
import copy
from datetime import datetime, timezone
import hashlib
import http.client
import http.server
import json
import os
from pathlib import Path
import queue
import re
import secrets
import signal
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import urllib.parse


ROOT = Path(__file__).resolve().parent.parent
MODEL_TEMPLATE = 'gpt-5.5'
CLI_PHASES = ('smoke', 'reasoning', 'workflow', 'subagent', 'multiturn', 'cancel')
PHASES = CLI_PHASES + ('plan',)
EXACT_MESSAGES = {
    'CODEX-SMOKE-OK', 'CODEX-REASONING-OK 3901', 'CODEX-MULTITURN-FIRST',
    'CODEX-CANCEL-FOLLOWUP-OK', 'CODEX-PLAN-MODE-OK',
}
MARKERS = {
    'CODEX-SMOKE-OK', 'CODEX-REASONING-OK', 'CODEX-REASONING-OK 3901', 'MONEY-SKILL-LOADED',
    'CODEX-WORKFLOW-OK', 'CODEX-MULTITURN-FIRST', 'CODEX-MULTITURN-OK',
    'CODEX-CANCEL-FOLLOWUP-OK', 'CODEX-PLAN-MODE-OK', 'VERIFIED: 11',
}


def sha(data):
    return hashlib.sha256(data).hexdigest()


def safe_error(error):
    return {'class': type(error).__name__}


def stderr_categories(value):
    patterns = {
        'config_error': r'(?i)(error loading config|unknown configuration field|invalid config)',
        'connection_error': r'(?i)(connection refused|connect error|bad gateway)',
        'auxiliary_auth_warning': r'(?i)(status 401|unauthorized)',
        'model_metadata_warning': r'(?i)unknown model .*fallback model metadata',
        'output_limit': r'(?i)(context window|token limit|length limit)',
    }
    return sorted(name for name, pattern in patterns.items() if re.search(pattern, value))


def tool_result_category(value):
    if not isinstance(value, str):
        return 'other'
    patterns = (
        ('invalid_fork_turns', r'(?i)\bfork_turns\b.{0,80}\b(invalid|expected|must|unsupported)\b'),
        ('unknown_model', r'(?i)\b(unknown|unsupported|unavailable)\b.{0,40}\bmodel\b'),
        ('task_context_unavailable', r'(?i)\b(task|thread|parent|supervisor)\b.{0,60}\b(context|service|runtime)\b.{0,40}\b(unavailable|missing|not available|required)\b'),
        ('unknown_tool', r'(?i)\b(unknown|unrecognized|not found)\b.{0,40}\btool\b'),
        ('invalid_arguments', r'(?i)\b(invalid argument|missing|required|expected)\b'),
        ('permission', r'(?i)\b(permission|not allowed|denied|approval)\b'),
        ('agent_limit', r'(?i)\b(agent limit|too many agents|maximum.{0,20}agents)\b'),
        ('upstream', r'(?i)\b(upstream|bad gateway|service unavailable)\b'),
        ('runtime', r'(?i)\b(runtime|supervisor|task context|thread context)\b'),
        ('error', r'(?i)\b(error|failed)\b'),
    )
    return next((name for name, pattern in patterns if re.search(pattern, value)), 'other')


def response_error_category(value):
    """Classify an upstream error without retaining its message or request data."""
    if not isinstance(value, str):
        return 'unspecified'
    patterns = (
        ('orphaned_tool_output',
         r'(?i)(no (matching )?(tool|function) call|call[_ ]?id.{0,80}(not found|unknown|missing)|'
         r'(tool|function).{0,40}output.{0,80}(without|missing|not found|unknown))'),
        ('previous_response', r'(?i)previous_response_id|previous response'),
        ('invalid_input', r'(?i)invalid.{0,40}(input|request|prompt)|malformed.{0,40}(input|request|prompt)'),
        ('context_limit', r'(?i)context.{0,30}(limit|length)|too many tokens'),
        ('rate_limit', r'(?i)rate.{0,20}limit|too many requests'),
        ('authentication', r'(?i)unauthori[sz]ed|authentication|api key'),
        ('server_error', r'(?i)internal server|service unavailable|upstream'),
    )
    return next((name for name, pattern in patterns if re.search(pattern, value)), 'other')


def parse_structured_spawn_success(value):
    """Parse only the installed v2 spawn tool's exact JSON success shape."""
    parsed = value
    if isinstance(parsed, str):
        try:
            parsed = json.loads(parsed)
        except ValueError:
            return None
    if not isinstance(parsed, dict) or not parsed or set(parsed) - {'task_name', 'nickname'}:
        return None
    if not isinstance(parsed.get('task_name'), str) or not parsed['task_name']:
        return None
    if 'nickname' in parsed and parsed['nickname'] is not None \
            and not isinstance(parsed['nickname'], str):
        return None
    return parsed


def structured_wait_completed(value):
    parsed = value
    if isinstance(parsed, str):
        try:
            parsed = json.loads(parsed)
        except ValueError:
            return False
    return (isinstance(parsed, dict) and set(parsed) == {'message', 'timed_out'}
            and parsed.get('message') == 'Wait completed.' and parsed.get('timed_out') is False)


def parse_v1_spawn_success(value):
    parsed = value
    if isinstance(parsed, str):
        try:
            parsed = json.loads(parsed)
        except ValueError:
            return None
    if not isinstance(parsed, dict) or set(parsed) - {'agent_id', 'nickname'}:
        return None
    agent_id = parsed.get('agent_id')
    if not isinstance(agent_id, str) or not re.fullmatch(
            r'[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}', agent_id):
        return None
    if 'nickname' in parsed and parsed['nickname'] is not None \
            and not isinstance(parsed['nickname'], str):
        return None
    return parsed


def structured_v1_wait_completed(value, expected_targets):
    parsed = value
    if isinstance(parsed, str):
        try:
            parsed = json.loads(parsed)
        except ValueError:
            return False
    if not isinstance(parsed, dict) or set(parsed) != {'status', 'timed_out'} \
            or parsed.get('timed_out') is not False:
        return False
    statuses = parsed.get('status')
    if not isinstance(statuses, dict) or len(statuses) != 1:
        return False
    agent_id, state = next(iter(statuses.items()))
    if agent_id not in expected_targets:
        return False
    return state == 'completed' or (isinstance(state, dict) and set(state) == {'completed'})


def canonical_spawn_task_matches(requested, returned):
    if not isinstance(requested, str) or not re.fullmatch(r'[a-z0-9_]+', requested):
        return False
    if not isinstance(returned, str):
        return False
    return returned == '/root/' + requested


def json_schema_matches(value, schema):
    if not isinstance(schema, dict):
        return True
    variants = schema.get('oneOf') or schema.get('anyOf')
    if isinstance(variants, list):
        return any(json_schema_matches(value, variant) for variant in variants)
    if isinstance(schema.get('enum'), list) and value not in schema['enum']:
        return False
    expected = schema.get('type')
    if isinstance(expected, list):
        return any(json_schema_matches(value, {**schema, 'type': item}) for item in expected)
    checks = {'string': lambda item: isinstance(item, str),
              'integer': lambda item: type(item) is int,
              'number': lambda item: type(item) in (int, float),
              'boolean': lambda item: type(item) is bool,
              'object': lambda item: isinstance(item, dict),
              'array': lambda item: isinstance(item, list),
              'null': lambda item: item is None}
    if expected in checks and not checks[expected](value):
        return False
    if expected == 'object':
        properties = schema.get('properties') or {}
        if any(key not in value for key in schema.get('required', [])):
            return False
        if schema.get('additionalProperties') is False and any(key not in properties for key in value):
            return False
        return all(key not in properties or json_schema_matches(item, properties[key])
                   for key, item in value.items())
    if expected == 'array' and isinstance(schema.get('items'), dict):
        return all(json_schema_matches(item, schema['items']) for item in value)
    if expected == 'string' and isinstance(schema.get('pattern'), str):
        return re.search(schema['pattern'], value) is not None
    return True


def toml_string(value):
    return json.dumps(str(value), ensure_ascii=True)


def valid_loopback(base):
    target = urllib.parse.urlsplit(base.rstrip('/'))
    return (target.scheme == 'http' and target.hostname in ('127.0.0.1', 'localhost')
            and target.port is not None and not target.path.rstrip('/'))


def default_codex():
    found = shutil.which('codex')
    if found:
        return Path(found)
    base = Path(os.environ.get('LOCALAPPDATA', '')) / 'OpenAI/Codex/bin'
    matches = sorted(base.glob('*/codex.exe'), key=lambda path: path.stat().st_mtime, reverse=True)
    if not matches:
        raise FileNotFoundError('installed Codex CLI was not found')
    return matches[0]


def child_env(codex_home, api_token):
    allowed = {
        'APPDATA', 'COMSPEC', 'HOMEDRIVE', 'HOMEPATH', 'LOCALAPPDATA',
        'NUMBER_OF_PROCESSORS', 'OS', 'PATH', 'PATHEXT', 'PROCESSOR_ARCHITECTURE',
        'PROCESSOR_IDENTIFIER', 'PROCESSOR_LEVEL', 'PROCESSOR_REVISION',
        'PROGRAMDATA', 'PROGRAMFILES', 'PROGRAMFILES(X86)', 'PROGRAMW6432',
        'SYSTEMDRIVE', 'SYSTEMROOT', 'TEMP', 'TMP', 'USERDOMAIN', 'USERNAME',
        'USERPROFILE', 'WINDIR',
    }
    env = {key: value for key, value in os.environ.items() if key.upper() in allowed}
    env['CODEX_HOME'] = str(codex_home)
    env['UART2LLM_CLIENT_API_KEY'] = api_token
    env['NO_COLOR'] = '1'
    env['NO_PROXY'] = '127.0.0.1,localhost'
    return env


def owned_process_options():
    if os.name == 'nt':
        return {'creationflags': subprocess.CREATE_NEW_PROCESS_GROUP | subprocess.CREATE_NO_WINDOW}
    return {'start_new_session': True}


def terminate_owned_process_tree(process, timeout=5):
    """Terminate only the process tree rooted at a process started by this runner."""
    if process.poll() is not None:
        return
    try:
        if os.name == 'nt':
            subprocess.run(['taskkill', '/PID', str(process.pid), '/T', '/F'],
                           stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                           stderr=subprocess.DEVNULL, timeout=timeout,
                           creationflags=subprocess.CREATE_NO_WINDOW, check=False)
        else:
            os.killpg(process.pid, signal.SIGKILL)
    except (OSError, subprocess.SubprocessError):
        try:
            process.kill()
        except OSError:
            pass
    try:
        process.wait(timeout=timeout)
    except subprocess.TimeoutExpired:
        try:
            process.kill()
        except OSError:
            pass


def run_owned_process(command, *, cwd, env, timeout):
    """Run an owned process with a wall-clock timeout independent of inherited pipes."""
    with tempfile.TemporaryFile() as stdout_file, tempfile.TemporaryFile() as stderr_file:
        process = subprocess.Popen(
            command, cwd=cwd, env=env, stdin=subprocess.DEVNULL,
            stdout=stdout_file, stderr=stderr_file, **owned_process_options())
        timed_out = False
        try:
            returncode = process.wait(timeout=timeout)
        except subprocess.TimeoutExpired:
            timed_out = True
            terminate_owned_process_tree(process)
            returncode = -1
        stdout_file.seek(0)
        stderr_file.seek(0)
        stdout = stdout_file.read().decode('utf-8', 'replace')
        stderr = stderr_file.read().decode('utf-8', 'replace')
    return subprocess.CompletedProcess(command, returncode, stdout, stderr), timed_out


def read_token(runtime, data_dir, kind):
    env = os.environ.copy()
    if data_dir:
        env['UART2LLM_DATA_DIR'] = str(data_dir)
    return subprocess.check_output([str(runtime), 'token', kind], text=True, encoding='utf-8', env=env,
                                   stderr=subprocess.DEVNULL).strip()


def build_catalog(codex, env, destination, model, multi_agent_version='v2'):
    raw = subprocess.check_output([str(codex), 'debug', 'models'], text=True, encoding='utf-8', env=env,
                                  stderr=subprocess.DEVNULL)
    models = json.loads(raw).get('models', [])
    template = next((value for value in models if value.get('slug') == MODEL_TEMPLATE), None)
    if template is None:
        raise RuntimeError('installed Codex model template is unavailable')
    template['slug'] = model
    template['display_name'] = model
    template['description'] = 'DeepSeek through local uart2llm Responses endpoint.'
    template.update({
        'prefer_websockets': False,
        'support_verbosity': True,
        'default_verbosity': 'low',
        'apply_patch_tool_type': 'freeform',
        'web_search_tool_type': 'text',
        'input_modalities': ['text', 'image'] if model == 'deepseek-flash' else ['text'],
        'supports_image_detail_original': model == 'deepseek-flash',
        'truncation_policy': {'mode': 'tokens', 'limit': 10000},
        'supports_parallel_tool_calls': True,
        'tool_mode': None,
        'multi_agent_version': multi_agent_version,
        'use_responses_lite': False,
        'include_skills_usage_instructions': False,
        'auto_review_model_override': None,
        'context_window': 1048576,
        'max_context_window': 1048576,
        'effective_context_window_percent': 95,
        'auto_compact_token_limit': None,
        'comp_hash': '3000',
        'reasoning_summary_format': 'experimental',
        'default_reasoning_summary': 'none',
        'default_reasoning_level': 'high',
        'supported_reasoning_levels': [
            {'effort': 'low', 'description': 'Fast responses with lighter reasoning'},
            {'effort': 'high', 'description': 'Extra high reasoning depth for complex problems'},
            {'effort': 'max', 'description': 'Maximum reasoning depth for the hardest problems'},
        ],
        'shell_type': 'shell_command',
        'visibility': 'list',
        'minimal_client_version': '0.144.0',
        'supported_in_api': True,
        'supports_search_tool': False,
        'experimental_supported_tools': [],
        'default_service_tier': None,
        'supports_reasoning_summaries': True,
        'availability_nux': None,
        'upgrade': None,
        'priority': 1 if model == 'deepseek-flash' else 2,
    })
    destination.write_text(json.dumps({'models': [template]}, ensure_ascii=True) + '\n', encoding='utf-8')
    return {'template': MODEL_TEMPLATE, 'slug': model, 'shell_type': template.get('shell_type'),
            'apply_patch_tool_type': template.get('apply_patch_tool_type'),
            'supports_search_tool': template.get('supports_search_tool'),
            'prefer_websockets': template.get('prefer_websockets'),
            'multi_agent_version': template.get('multi_agent_version'),
            'metadata_source': 'DeepSeek official Codex catalog fields over installed instructions'}


class Trace:
    def __init__(self):
        self.events = Counter()
        self.items = Counter()
        self.item_started = Counter()
        self.markers = set()
        self.thread_ids = []
        self.turn_completed = 0
        self.turn_failed = 0
        self.usage = Counter()
        self.collaboration = Counter()
        self.collaboration_started = Counter()
        self.error_statuses = Counter()
        self.error_endpoints = Counter()
        self.exact_messages = Counter()
        self.plan_updates = []

    def consume_line(self, line):
        try:
            event = json.loads(line)
        except (TypeError, ValueError):
            return False
        kind = event.get('type')
        if not isinstance(kind, str):
            return False
        self.events[kind] += 1
        if kind == 'thread.started' and isinstance(event.get('thread_id'), str):
            self.thread_ids.append(event['thread_id'])
        if kind == 'turn.completed':
            self.turn_completed += 1
            for key, value in (event.get('usage') or {}).items():
                if type(value) is int:
                    self.usage[key] += value
        elif kind == 'turn.failed':
            self.turn_failed += 1
        if kind in ('error', 'turn.failed'):
            message = event.get('message') or (event.get('error') or {}).get('message') or ''
            status = re.search(r'\bstatus\s+(\d{3})\b', message, re.IGNORECASE)
            endpoint = re.search(r'url:\s+(https?://[^\s,]+)', message, re.IGNORECASE)
            if status:
                self.error_statuses[status.group(1)] += 1
            if endpoint:
                path = urllib.parse.urlsplit(endpoint.group(1)).path
                self.error_endpoints[path or '/'] += 1
        item = event.get('item')
        if isinstance(item, dict) and isinstance(item.get('type'), str):
            item_type = item['type']
            if kind == 'item.started':
                self.item_started[item_type] += 1
                if item_type == 'collab_tool_call':
                    tool = item.get('tool') if isinstance(item.get('tool'), str) else 'unknown'
                    self.collaboration_started[tool] += 1
            if kind == 'item.completed':
                self.items[item_type] += 1
                if item_type == 'collab_tool_call':
                    tool = item.get('tool') if isinstance(item.get('tool'), str) else 'unknown'
                    status = item.get('status') if isinstance(item.get('status'), str) else 'unknown'
                    self.collaboration[tool + ':' + status] += 1
            if item_type == 'agent_message' and kind == 'item.completed':
                text = item.get('text') or ''
                self.markers.update(marker for marker in MARKERS if marker in text)
                stripped = text.strip()
                if stripped in EXACT_MESSAGES:
                    self.exact_messages[stripped] += 1
            if item_type == 'plan_update' and kind == 'item.completed':
                steps = item.get('plan') or item.get('items') or []
                statuses = [step.get('status') for step in steps if isinstance(step, dict)]
                self.plan_updates.append({'steps': len(statuses),
                    'all_completed': bool(statuses) and all(status == 'completed' for status in statuses)})
        return True

    def summary(self):
        return {'events': dict(self.events), 'completed_items': dict(self.items),
                'started_items': dict(self.item_started), 'markers': sorted(self.markers),
                'thread_count': len(set(self.thread_ids)), 'turn_completed': self.turn_completed,
                'turn_failed': self.turn_failed, 'usage': dict(self.usage),
                'collaboration': dict(self.collaboration),
                'collaboration_started': dict(self.collaboration_started),
                'exact_messages': dict(self.exact_messages), 'plan_updates': self.plan_updates,
                'error_statuses': dict(self.error_statuses),
                'error_endpoints': dict(self.error_endpoints)}


class AppServerTrace:
    """Retain only structural app-server evidence and known fixture markers."""
    def __init__(self):
        self.notifications = Counter()
        self.started_items = Counter()
        self.completed_items = Counter()
        self.markers = set()
        self.plan_markers = set()
        self.turn_statuses = Counter()
        self.completed_turn_ids = set()
        self.rpc_error_codes = Counter()

    def consume(self, message):
        if not isinstance(message, dict):
            return
        if 'error' in message:
            code_value = (message.get('error') or {}).get('code')
            if type(code_value) is int:
                self.rpc_error_codes[str(code_value)] += 1
        method = message.get('method')
        if not isinstance(method, str):
            return
        self.notifications[method] += 1
        params = message.get('params') or {}
        if method == 'item/started':
            item_type = (params.get('item') or {}).get('type')
            if isinstance(item_type, str):
                self.started_items[item_type] += 1
        elif method == 'item/completed':
            item = params.get('item') or {}
            item_type = item.get('type')
            if isinstance(item_type, str):
                self.completed_items[item_type] += 1
            text = item.get('text') if item_type in ('agentMessage', 'plan') else ''
            if isinstance(text, str):
                self.markers.update(marker for marker in MARKERS if marker in text)
                if item_type == 'plan':
                    self.plan_markers.update(marker for marker in MARKERS if marker in text)
        elif method == 'turn/completed':
            turn = params.get('turn') or {}
            status = turn.get('status')
            if isinstance(status, str):
                self.turn_statuses[status] += 1
            if isinstance(turn.get('id'), str):
                self.completed_turn_ids.add(turn['id'])

    def summary(self):
        return {'notifications': dict(self.notifications),
                'started_items': dict(self.started_items),
                'completed_items': dict(self.completed_items),
                'markers': sorted(self.markers), 'plan_markers': sorted(self.plan_markers),
                'turn_statuses': dict(self.turn_statuses),
                'rpc_error_codes': dict(self.rpc_error_codes)}


class Management:
    def __init__(self, base, token):
        self.target = urllib.parse.urlsplit(base.rstrip('/'))
        if (self.target.scheme != 'http'
                or self.target.hostname not in ('127.0.0.1', 'localhost')):
            raise ValueError('management base must be loopback HTTP')
        self.token = token

    def get(self, resource):
        connection = http.client.HTTPConnection(self.target.hostname, self.target.port or 80, timeout=8)
        try:
            prefix = self.target.path.rstrip('/')
            connection.request('GET', prefix + '/admin/v1/' + resource,
                               headers={'Authorization': 'Bearer ' + self.token})
            response = connection.getresponse()
            if response.status != 200:
                raise RuntimeError('local management request failed')
            return json.load(response)
        finally:
            connection.close()

    def wait_idle(self, seconds=20):
        deadline = time.monotonic() + seconds
        value = self.get('metrics')
        while value.get('active') != 0 and time.monotonic() < deadline:
            time.sleep(0.1)
            value = self.get('metrics')
        return value


class ResponsesObserver:
    """Loopback-only transparent observer that retains tool-shape metadata."""
    def __init__(self, upstream):
        self.upstream = urllib.parse.urlsplit(upstream.rstrip('/'))
        if (self.upstream.scheme != 'http'
                or self.upstream.hostname not in ('127.0.0.1', 'localhost')
                or self.upstream.port is None):
            raise ValueError('observer upstream must be loopback HTTP with an explicit port')
        self.lock = threading.Lock()
        self.request_count = 0
        self.tool_shapes = []
        self.output_calls = []
        self.tool_result_inputs = Counter()
        self.tool_results = {}
        self.call_tools = {}
        self.call_argument_values = {}
        self.call_wait_targets = {}
        self.spawn_agent_values = {}
        self.request_result_hashes = {}
        self.request_shapes = []
        self.response_errors = Counter()
        self.next_context_id = 1
        self.allowed_tool_names = set()
        self.top_level_tools = set()
        self.namespace_members = {}
        self.allowed_argument_keys = {}
        self.argument_schemas = {}
        self.connection_lock = threading.Lock()
        self.connections = set()
        self.statuses = Counter()
        owner = self

        class Handler(http.server.BaseHTTPRequestHandler):
            protocol_version = 'HTTP/1.0'

            def log_message(self, _format, *_args):
                return

            def do_POST(self):
                length = int(self.headers.get('Content-Length', '0'))
                body = self.rfile.read(length)
                context_id = owner.observe_request(body)
                connection = http.client.HTTPConnection(
                    owner.upstream.hostname, owner.upstream.port, timeout=480)
                with owner.connection_lock:
                    owner.connections.add(connection)
                headers = {key: value for key, value in self.headers.items()
                           if key.lower() not in ('host', 'connection', 'content-length',
                                                  'transfer-encoding', 'accept-encoding')}
                headers['Content-Length'] = str(len(body))
                try:
                    connection.request('POST', owner.upstream.path.rstrip('/') + self.path,
                                       body=body, headers=headers)
                    response = connection.getresponse()
                    with owner.lock:
                        owner.statuses[str(response.status)] += 1
                    self.send_response(response.status)
                    for key, value in response.getheaders():
                        if key.lower() not in ('connection', 'content-length', 'transfer-encoding'):
                            self.send_header(key, value)
                    self.send_header('Connection', 'close')
                    self.end_headers()
                    while True:
                        line = response.readline()
                        if not line:
                            break
                        owner.observe_response_line(line, context_id)
                        self.wfile.write(line)
                        self.wfile.flush()
                except (BrokenPipeError, ConnectionResetError, OSError, http.client.HTTPException):
                    return
                finally:
                    with owner.connection_lock:
                        owner.connections.discard(connection)
                    connection.close()

        class ObserverServer(http.server.ThreadingHTTPServer):
            daemon_threads = True
            block_on_close = False

        self.server = ObserverServer(('127.0.0.1', 0), Handler)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    @property
    def base(self):
        return 'http://127.0.0.1:' + str(self.server.server_port)

    def reset_observations(self):
        with self.lock:
            self.request_count = 0
            self.tool_shapes.clear()
            self.output_calls.clear()
            self.tool_result_inputs.clear()
            self.tool_results.clear()
            self.call_tools.clear()
            self.call_argument_values.clear()
            self.call_wait_targets.clear()
            self.spawn_agent_values.clear()
            self.request_result_hashes.clear()
            self.request_shapes = []
            self.response_errors = Counter()
            self.next_context_id = 1
            self.allowed_tool_names.clear()
            self.top_level_tools.clear()
            self.namespace_members.clear()
            self.allowed_argument_keys.clear()
            self.argument_schemas.clear()
            self.statuses.clear()

    def observe_request(self, body):
        with self.lock:
            context_id = self.next_context_id
            self.next_context_id += 1
        shapes = []
        result_records = []
        try:
            value = json.loads(body)
            if isinstance(value, dict):
                inputs = value.get('input', [])
                input_types = Counter(item.get('type') for item in inputs
                                      if isinstance(item, dict) and isinstance(item.get('type'), str))
                shape = {
                    'input_types': dict(input_types),
                    'has_previous_response_id': isinstance(value.get('previous_response_id'), str),
                }
                with self.lock:
                    if not hasattr(self, 'request_shapes'):
                        self.request_shapes = []
                    if shape not in self.request_shapes:
                        self.request_shapes.append(shape)
            for tool in value.get('tools', []) if isinstance(value, dict) else []:
                if not isinstance(tool, dict):
                    continue
                shape = {'type': tool.get('type') if isinstance(tool.get('type'), str) else None}
                for key in ('name', 'namespace'):
                    if isinstance(tool.get(key), str):
                        shape[key] = tool[key]
                        self.allowed_tool_names.add(tool[key])
                members = tool.get('tools') or tool.get('functions')
                if isinstance(members, list):
                    member_shapes = []
                    for member in members:
                        if not isinstance(member, dict) or not isinstance(member.get('name'), str):
                            continue
                        name = member['name']
                        self.allowed_tool_names.add(name)
                        properties = (member.get('parameters') or {}).get('properties') or {}
                        keys = sorted(key for key in properties if re.fullmatch(r'[A-Za-z0-9_-]{1,80}', key))
                        self.allowed_argument_keys[(tool.get('name'), name)] = set(keys)
                        self.argument_schemas[(tool.get('name'), name)] = member.get('parameters') or {}
                        member_shapes.append({'name': name, 'parameter_keys': keys})
                    shape['members'] = sorted(member_shapes, key=lambda member: member['name'])
                    if isinstance(tool.get('name'), str):
                        self.namespace_members[tool['name']] = {member['name'] for member in member_shapes}
                elif isinstance(tool.get('name'), str):
                    self.top_level_tools.add(tool['name'])
                    properties = (tool.get('parameters') or {}).get('properties') or {}
                    keys = {key for key in properties if re.fullmatch(r'[A-Za-z0-9_-]{1,80}', key)}
                    self.allowed_argument_keys[(None, tool['name'])] = keys
                    self.argument_schemas[(None, tool['name'])] = tool.get('parameters') or {}
                shapes.append(shape)
            for item in value.get('input', []) if isinstance(value, dict) else []:
                if isinstance(item, dict) and item.get('type') == 'function_call_output':
                    call_id = item.get('call_id')
                    call_hash = sha(call_id.encode()) if isinstance(call_id, str) else None
                    with self.lock:
                        tool = self.call_tools.get(call_hash)
                    category = tool_result_category(item.get('output'))
                    spawn_task_matches = None
                    identity_conflict = False
                    if (tool and tool.get('name') == 'spawn_agent'
                            and tool.get('namespace') in ('collaboration', 'multi_agent_v1')
                            and tool.get('namespace_matches_advertised')
                            and tool.get('arguments_schema_valid')):
                        if tool.get('namespace') == 'multi_agent_v1':
                            spawn_result = parse_v1_spawn_success(item.get('output'))
                            if spawn_result:
                                previous_agent = self.spawn_agent_values.get(call_hash)
                                identity_conflict = (previous_agent is not None
                                    and previous_agent != spawn_result['agent_id'])
                                if previous_agent is None:
                                    self.spawn_agent_values[call_hash] = spawn_result['agent_id']
                                spawn_task_matches = True
                                category = 'spawn_success'
                        else:
                            spawn_result = parse_structured_spawn_success(item.get('output'))
                        if spawn_result and tool.get('namespace') == 'collaboration':
                            expected = self.call_argument_values.get(call_hash)
                            spawn_task_matches = canonical_spawn_task_matches(
                                expected, spawn_result['task_name'])
                            category = ('spawn_success' if spawn_task_matches
                                        else 'spawn_task_mismatch')
                    if (tool and tool.get('name') == 'wait_agent'
                            and tool.get('namespace') in ('collaboration', 'multi_agent_v1')
                            and tool.get('namespace_matches_advertised')
                            and tool.get('arguments_schema_valid')
                            and ((tool.get('namespace') == 'collaboration'
                                  and structured_wait_completed(item.get('output')))
                                 or (tool.get('namespace') == 'multi_agent_v1'
                                     and structured_v1_wait_completed(
                                         item.get('output'), self.call_wait_targets.get(call_hash, set()))))):
                        category = 'wait_completed'
                    record = {'call_sha256': call_hash, 'type': item['type'],
                              'categories': [category], 'conflict': identity_conflict}
                    if spawn_task_matches is not None:
                        record['spawn_task_matches_arguments'] = spawn_task_matches
                    result_records.append(record)
        except (ValueError, AttributeError):
            shapes = [{'type': 'unparseable'}]
        with self.lock:
            self.request_count += 1
            self.request_result_hashes[context_id] = {
                record['call_sha256'] for record in result_records if record['call_sha256']}
            for record in result_records:
                category = record['categories'][0]
                key = record['call_sha256'] or 'missing:' + record['type'] + ':' + category
                if key not in self.tool_results:
                    self.tool_results[key] = record
                    self.tool_result_inputs[record['type'] + ':' + category] += 1
                else:
                    existing = self.tool_results[key]
                    categories = set(existing['categories']) | {category}
                    existing['categories'] = sorted(categories)
                    existing['conflict'] = (existing.get('conflict', False)
                        or record.get('conflict', False) or len(categories) > 1)
                    if 'spawn_task_matches_arguments' in record:
                        previous = existing.get('spawn_task_matches_arguments')
                        current = record['spawn_task_matches_arguments']
                        existing['spawn_task_matches_arguments'] = current if previous is None else previous and current
            if shapes not in self.tool_shapes:
                self.tool_shapes.append(shapes)
        return context_id

    def observe_response_line(self, line, context_id=None):
        if not line.startswith(b'data:'):
            return
        try:
            value = json.loads(line[5:].strip())
        except ValueError:
            return
        event_type = value.get('type')
        if event_type in ('error', 'response.failed'):
            error = value.get('error')
            if not isinstance(error, dict):
                response = value.get('response')
                error = response.get('error') if isinstance(response, dict) else None
            error = error if isinstance(error, dict) else {}
            record = {
                'event_type': event_type,
                'error_type': error.get('type') if isinstance(error.get('type'), str) else 'unspecified',
                'error_code': error.get('code') if isinstance(error.get('code'), str) else 'unspecified',
                'message_category': response_error_category(error.get('message')),
            }
            with self.lock:
                if not hasattr(self, 'response_errors'):
                    self.response_errors = Counter()
                self.response_errors[json.dumps(record, sort_keys=True)] += 1
        if value.get('type') != 'response.output_item.done':
            return
        item = value.get('item') or value.get('output_item') or {}
        if not isinstance(item, dict) or item.get('type') not in ('function_call', 'custom_tool_call'):
            return
        call = {'type': item.get('type')}
        raw_name, raw_namespace = item.get('name'), item.get('namespace')
        namespace_match = (isinstance(raw_namespace, str) and isinstance(raw_name, str)
                           and raw_name in self.namespace_members.get(raw_namespace, set()))
        top_level_match = raw_namespace is None and raw_name in self.top_level_tools
        call['namespace_matches_advertised'] = namespace_match
        call['name'] = raw_name if namespace_match or top_level_match else 'unrecognized'
        if isinstance(raw_namespace, str):
            call['namespace'] = raw_namespace if raw_namespace in self.namespace_members else 'unrecognized'
        if isinstance(item.get('call_id'), str):
            call['call_sha256'] = sha(item['call_id'].encode())
        arguments = item.get('arguments')
        spawn_argument_value = None
        wait_target_values = None
        try:
            parsed = json.loads(arguments) if isinstance(arguments, str) else arguments
        except ValueError:
            parsed = None
        if isinstance(parsed, dict):
            allowed = self.allowed_argument_keys.get(
                (raw_namespace if namespace_match else None, raw_name if namespace_match or top_level_match else None),
                set())
            schema = self.argument_schemas.get(
                (raw_namespace if namespace_match else None, raw_name if namespace_match or top_level_match else None))
            call['argument_count'] = len(parsed)
            call['recognized_argument_types'] = {
                key: type(value).__name__ for key, value in parsed.items() if key in allowed}
            call['unrecognized_argument_count'] = sum(key not in allowed for key in parsed)
            call['arguments_schema_valid'] = bool(schema) and json_schema_matches(parsed, schema)
            if (namespace_match and raw_namespace == 'collaboration' and raw_name == 'spawn_agent'
                    and isinstance(parsed.get('task_name'), str) and call.get('call_sha256')):
                spawn_argument_value = parsed['task_name']
            if (namespace_match and raw_namespace == 'multi_agent_v1' and raw_name == 'wait_agent'
                    and isinstance(parsed.get('targets'), list) and call.get('call_sha256')
                    and all(isinstance(target, str) for target in parsed['targets'])):
                wait_target_values = set(parsed['targets'])
            if namespace_match and raw_namespace == 'multi_agent_v1' and raw_name == 'spawn_agent':
                call['fork_context_disabled'] = parsed.get('fork_context') is False
        if len(call) > 1:
            with self.lock:
                if call.get('call_sha256'):
                    call_hash = call['call_sha256']
                    metadata = {
                        key: call.get(key) for key in ('name', 'namespace',
                            'namespace_matches_advertised', 'arguments_schema_valid',
                            'fork_context_disabled')}
                    metadata['context_id'] = context_id
                    previous = self.call_tools.get(call_hash)
                    if previous is None:
                        metadata['metadata_conflict'] = False
                        self.call_tools[call_hash] = metadata
                        if spawn_argument_value is not None:
                            self.call_argument_values[call_hash] = spawn_argument_value
                        if wait_target_values is not None:
                            self.call_wait_targets[call_hash] = wait_target_values
                        self.output_calls.append(call)
                    else:
                        comparable = {key: value for key, value in previous.items()
                                      if key not in ('context_id', 'metadata_conflict')}
                        private_conflict = (spawn_argument_value is not None
                            and spawn_argument_value != self.call_argument_values.get(call_hash))
                        private_conflict = private_conflict or (wait_target_values is not None
                            and wait_target_values != self.call_wait_targets.get(call_hash))
                        if comparable != {key: metadata.get(key) for key in comparable} \
                                or previous.get('context_id') != context_id or private_conflict:
                            previous['metadata_conflict'] = True
                            for recorded in self.output_calls:
                                if recorded.get('call_sha256') == call_hash:
                                    recorded['metadata_conflict'] = True
                else:
                    self.output_calls.append(call)

    def close(self):
        self.server.shutdown()
        with self.connection_lock:
            connections = list(self.connections)
        for connection in connections:
            connection.close()
        self.server.server_close()
        self.thread.join(timeout=5)

    def summary(self):
        with self.lock:
            output_calls = copy.deepcopy(self.output_calls)
            successful_spawns = {call_hash for call_hash, result in self.tool_results.items()
                if result.get('categories') == ['spawn_success'] and not result.get('conflict')}
            for call in output_calls:
                metadata = self.call_tools.get(call.get('call_sha256'), {})
                if call.get('name') == 'wait_agent':
                    prior_results = self.request_result_hashes.get(metadata.get('context_id'), set())
                    call['continues_successful_spawn_result'] = bool(
                        successful_spawns & prior_results)
                    if call.get('namespace') == 'multi_agent_v1':
                        prior_agent_ids = {self.spawn_agent_values[spawn_hash]
                            for spawn_hash in successful_spawns & prior_results
                            if spawn_hash in getattr(self, 'spawn_agent_values', {})}
                        call['targets_same_spawn_agent'] = (
                            getattr(self, 'call_wait_targets', {}).get(
                                call.get('call_sha256')) == prior_agent_ids
                            and len(prior_agent_ids) == 1)
            return {'request_count': self.request_count, 'statuses': dict(self.statuses),
                    'distinct_request_shapes': copy.deepcopy(getattr(self, 'request_shapes', [])),
                    'response_errors': [dict(json.loads(value), count=count)
                        for value, count in sorted(getattr(self, 'response_errors', {}).items())],
                    'distinct_tool_shapes': copy.deepcopy(self.tool_shapes),
                    'output_calls': output_calls,
                    'tool_result_inputs': dict(self.tool_result_inputs),
                    'tool_results': copy.deepcopy(sorted(self.tool_results.values(),
                                           key=lambda value: value.get('call_sha256') or ''))}


def subagent_observer_evidence(summary):
    calls = {call.get('call_sha256'): call for call in summary.get('output_calls', [])
             if call.get('call_sha256')}
    results = {result.get('call_sha256'): result for result in summary.get('tool_results', [])
               if result.get('call_sha256')}
    spawn_calls = [call for call in calls.values() if call.get('name') == 'spawn_agent']
    advertised_namespaces = {shape.get('name') for request in summary.get('distinct_tool_shapes', [])
                             for shape in request if shape.get('type') == 'namespace'}
    v1_schema_only = ('multi_agent_v1' in advertised_namespaces
                      and 'collaboration' not in advertised_namespaces)
    valid_spawns = [call for call in spawn_calls
                    if call.get('namespace_matches_advertised')
                    and call.get('namespace') == 'multi_agent_v1'
                    and call.get('arguments_schema_valid')
                    and call.get('fork_context_disabled') is True
                    and not call.get('metadata_conflict')
                    and results.get(call.get('call_sha256'), {}).get('categories') == ['spawn_success']
                    and not results.get(call.get('call_sha256'), {}).get('conflict')
                    and results.get(call.get('call_sha256'), {}).get(
                        'spawn_task_matches_arguments') is True]
    waits = [call for call in calls.values()
             if call.get('name') == 'wait_agent'
             and call.get('namespace') == 'multi_agent_v1'
             and call.get('namespace_matches_advertised') and call.get('arguments_schema_valid')
             and not call.get('metadata_conflict')
             and call.get('continues_successful_spawn_result')
             and call.get('targets_same_spawn_agent')]
    wait_completed = any(results.get(call.get('call_sha256'), {}).get('categories') == ['wait_completed']
                         and not results.get(call.get('call_sha256'), {}).get('conflict')
                         for call in waits)
    return {
        'spawn_calls': len(spawn_calls),
        'successful_spawn_calls': len(valid_spawns),
        'failed_spawn_results': Counter(
            ','.join(results.get(call.get('call_sha256'), {}).get('categories', ['missing']))
            for call in spawn_calls if call not in valid_spawns),
        'valid_wait_calls': len(waits),
        'normal_wait_result_observed': wait_completed,
        'v1_schema_only': v1_schema_only,
    }


class CodexRunner:
    def __init__(self, codex, home, workspace, gateway_base, model, reasoning, api_token,
                 multi_agent_version='v2'):
        self.codex = codex
        self.home = home
        self.workspace = workspace
        self.model = model
        self.reasoning = reasoning
        self.gateway_base = gateway_base.rstrip('/')
        self.env = child_env(home, api_token)
        self.catalog_path = home / 'models.json'
        self.catalog = build_catalog(codex, self.env, self.catalog_path, model, multi_agent_version)
        self.multi_agent_version = multi_agent_version
        self.config = [
            'model_provider=' + toml_string('uart2llm'),
            'model_providers.uart2llm.name=' + toml_string('uart2llm local Responses'),
            'model_providers.uart2llm.base_url=' + toml_string(gateway_base.rstrip('/') + '/v1'),
            'model_providers.uart2llm.env_key=' + toml_string('UART2LLM_CLIENT_API_KEY'),
            'model_providers.uart2llm.wire_api=' + toml_string('responses'),
            'model_providers.uart2llm.request_max_retries=0',
            'model_providers.uart2llm.stream_max_retries=0',
            'model_providers.uart2llm.supports_websockets=false',
            'model_catalog_json=' + toml_string(self.catalog_path),
            'model_reasoning_effort=' + toml_string(reasoning),
            'web_search=' + toml_string('disabled'),
            'approval_policy=' + toml_string('never'),
            'sandbox_mode=' + toml_string('danger-full-access'),
            'features.multi_agent=false',
            'features.multi_agent_v2=false',
        ]

    def base_command(self, ephemeral=True):
        command = [str(self.codex), 'exec', '--ignore-user-config', '--ignore-rules',
                   '--strict-config', '--json', '--color', 'never', '--skip-git-repo-check',
                   '-C', str(self.workspace), '-s', 'danger-full-access', '-m', self.model]
        if ephemeral:
            command.append('--ephemeral')
        for value in self.config:
            command.extend(['-c', value])
        return command

    def run(self, prompt, timeout=420, ephemeral=True, resume=None, enable_agents=False):
        command = (self.resume_command(resume) if resume
                   else self.base_command(ephemeral=ephemeral))
        if enable_agents:
            command.extend(['-c', 'features.multi_agent=true', '-c', 'agents.enabled=true'])
            if self.multi_agent_version == 'v2':
                command.extend(['-c', 'features.multi_agent_v2=true'])
        command.append(prompt)
        completed, timed_out = run_owned_process(
            command, cwd=self.workspace, env=self.env, timeout=timeout)
        stdout, stderr, returncode = completed.stdout, completed.stderr, completed.returncode
        trace = Trace()
        for line in stdout.splitlines():
            trace.consume_line(line)
        return trace, {'returncode': returncode, 'timed_out': timed_out,
                       'stderr_bytes': len(stderr.encode()), 'stderr_sha256': sha(stderr.encode()),
                       'stderr_categories': stderr_categories(stderr)}

    def start(self, prompt):
        command = self.base_command(ephemeral=True) + [prompt]
        return subprocess.Popen(command, cwd=self.workspace, env=self.env, text=True,
                                encoding='utf-8', errors='replace',
                                stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                stdin=subprocess.DEVNULL,
                                bufsize=1, **owned_process_options())

    def resume_command(self, thread_id):
        command = [str(self.codex), 'exec', 'resume', thread_id,
                   '--ignore-user-config', '--ignore-rules', '--strict-config', '--json',
                   '--skip-git-repo-check', '-m', self.model]
        for value in self.config:
            command.extend(['-c', value])
        return command

    def app_server_command(self):
        command = [str(self.codex), 'app-server', '--stdio', '--strict-config']
        for value in self.config:
            command.extend(['-c', value])
        return command

class AppServerClient:
    """Bounded JSON-RPC client for one owned Codex app-server subprocess."""
    def __init__(self, runner):
        self.process = subprocess.Popen(
            runner.app_server_command(), cwd=runner.workspace, env=runner.env,
            text=True, encoding='utf-8', errors='replace', bufsize=1,
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
            **owned_process_options())
        self.messages = queue.Queue()
        self.stderr_parts = []
        self.next_id = 1
        self.stdout_thread = threading.Thread(target=self._read_stdout, daemon=True)
        self.stderr_thread = threading.Thread(target=self._read_stderr, daemon=True)
        self.stdout_thread.start()
        self.stderr_thread.start()

    def _read_stdout(self):
        for line in self.process.stdout:
            try:
                self.messages.put(json.loads(line))
            except ValueError:
                self.messages.put({'_invalid_json': True})
        self.messages.put(None)

    def _read_stderr(self):
        for part in self.process.stderr:
            self.stderr_parts.append(part)

    def send(self, value):
        self.process.stdin.write(json.dumps(value, ensure_ascii=True) + '\n')
        self.process.stdin.flush()

    def request(self, method, params, trace, timeout=30):
        request_id = self.next_id
        self.next_id += 1
        self.send({'id': request_id, 'method': method, 'params': params})
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            try:
                message = self.messages.get(timeout=min(0.25, max(0.01, deadline-time.monotonic())))
            except queue.Empty:
                if self.process.poll() is not None:
                    break
                continue
            if message is None:
                break
            trace.consume(message)
            if message.get('id') == request_id:
                if message.get('error') is not None:
                    raise RuntimeError('app_server_rpc_error')
                return message.get('result') or {}
        raise TimeoutError('app_server_rpc_timeout')

    def wait_turn(self, trace, turn_id, timeout=420):
        if turn_id in trace.completed_turn_ids:
            return
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            try:
                message = self.messages.get(timeout=min(0.25, max(0.01, deadline-time.monotonic())))
            except queue.Empty:
                if self.process.poll() is not None:
                    break
                continue
            if message is None:
                break
            trace.consume(message)
            if (message.get('method') == 'turn/completed'
                    and (message.get('params') or {}).get('turn', {}).get('id') == turn_id):
                return
        raise TimeoutError('app_server_turn_timeout')

    def close(self):
        try:
            self.process.stdin.close()
        except (BrokenPipeError, OSError):
            pass
        try:
            self.process.wait(timeout=8)
        except subprocess.TimeoutExpired:
            self.process.terminate()
            try:
                self.process.wait(timeout=5)
            except subprocess.TimeoutExpired:
                terminate_owned_process_tree(self.process)
        self.stdout_thread.join(timeout=3)
        self.stderr_thread.join(timeout=3)
        stderr = ''.join(self.stderr_parts)
        return {'returncode': self.process.returncode,
                'stderr_bytes': len(stderr.encode()),
                'stderr_sha256': sha(stderr.encode()),
                'stderr_categories': stderr_categories(stderr)}


def prepare_workspace(workspace, codex_home):
    workspace.mkdir(parents=True, exist_ok=False)
    (workspace / 'AGENTS.md').write_text(
        'This is an isolated synthetic acceptance workspace. Work only here. Do not use network '\
        'tools, read credentials, or change configuration. Use only the requested tools.\n', encoding='utf-8')
    (workspace / 'price.py').write_text(
        'def total_cents(unit_cents, quantity, discount_percent=0):\n'
        '    return int(unit_cents * quantity * (1 - discount_percent / 100))\n', encoding='utf-8')
    (workspace / 'requirements.md').write_text(
        '# Synthetic shop contract\nReturn integer cents. Inputs must be integers (booleans excluded).\n'
        'Unit cents and quantity must be nonnegative; discount is an integer from 0 to 100.\n'
        'Raise ValueError for invalid inputs. Calculate with integer arithmetic and round a fractional cent half up.\n',
        encoding='utf-8')
    (workspace / 'verify.py').write_text(
        'from price import total_cents\n'
        'checks=[(101,1,50,51),(199,3,15,507),(100,0,20,0),(17,2,100,0),(100000000000000001,3,0,300000000000000003)]\n'
        'for u,q,d,w in checks: assert total_cents(u,q,d)==w\n'
        'for args in [(-1,2,0),(1,-1,0),(1,1,101),(1,1,-1),(True,1,0),(1,1.5,0)]:\n'
        '    try: total_cents(*args)\n'
        '    except ValueError: pass\n'
        '    else: raise AssertionError(args)\n'
        'print("VERIFIED: 11")\n', encoding='utf-8')
    nonce = 'child-' + secrets.token_hex(12)
    (workspace / 'child.txt').write_text(nonce + '\n', encoding='ascii')
    skill = codex_home / 'skills/money-review/SKILL.md'
    skill.parent.mkdir(parents=True, exist_ok=True)
    skill.write_text('''---
name: money-review
description: Repair and verify the isolated integer-money fixture.
---
Read requirements.md and price.py. Use integer arithmetic, half-up rounding, and
strict integer validation. Put the exact marker MONEY-SKILL-LOADED in proof.txt
so acceptance can prove this skill was loaded. Only edit price.py and proof.txt,
run verify.py, and finish with CODEX-WORKFLOW-OK.
''', encoding='utf-8')
    return nonce


def successful(trace, meta, marker):
    observed = (trace.exact_messages[marker] == 1 if marker in EXACT_MESSAGES
                else marker in trace.markers)
    return meta['returncode'] == 0 and trace.turn_completed == 1 and trace.turn_failed == 0 and observed


def no_tool_activity(trace):
    output_types = {'agent_message', 'reasoning'}
    return all(item_type in output_types
               for item_type in set(trace.items) | set(trace.item_started))


def completed_spawn_exactly_once(trace):
    return (trace.collaboration_started['spawn_agent'] == 1
            and trace.collaboration['spawn_agent:completed'] == 1)


def final_plan_completed(trace):
    return bool(trace.plan_updates) and trace.plan_updates[-1]['all_completed']


def merge_trace(target, source):
    target.events.update(source.events)
    target.items.update(source.items)
    target.item_started.update(source.item_started)
    target.markers.update(source.markers)
    target.thread_ids.extend(source.thread_ids)
    target.turn_completed += source.turn_completed
    target.turn_failed += source.turn_failed
    target.usage.update(source.usage)
    target.collaboration.update(source.collaboration)
    target.collaboration_started.update(source.collaboration_started)
    target.exact_messages.update(source.exact_messages)
    target.plan_updates.extend(source.plan_updates)
    target.error_statuses.update(source.error_statuses)
    target.error_endpoints.update(source.error_endpoints)


def run_smoke(runner):
    trace, meta = runner.run('Reply with exactly CODEX-SMOKE-OK. Do not use tools.')
    return {'process_succeeded': meta['returncode'] == 0, 'turn_completed': trace.turn_completed == 1,
            'exact_message_received': trace.exact_messages['CODEX-SMOKE-OK'] == 1,
            'no_tools_used': no_tool_activity(trace)}, trace, meta


def run_reasoning(runner):
    trace, meta = runner.run('Reason carefully about 47 * 83. Use no tools. Reply exactly '
                             'CODEX-REASONING-OK followed by a space and the integer result.')
    return {'process_succeeded': meta['returncode'] == 0, 'turn_completed': trace.turn_completed == 1,
            'native_reasoning_observed': (trace.items['reasoning'] > 0
                or trace.usage['reasoning_output_tokens'] > 0),
            'exact_result_received': trace.exact_messages['CODEX-REASONING-OK 3901'] == 1}, trace, meta


def run_workflow(runner, workspace):
    original_price = sha((workspace / 'price.py').read_bytes())
    before = {name: sha((workspace / name).read_bytes())
              for name in ('requirements.md', 'verify.py', 'child.txt', 'AGENTS.md')}
    edit, edit_meta = runner.run(
        'Use the named $money-review skill now. Read its SKILL.md, requirements.md, and price.py. '
        'Use apply_patch to repair price.py, create proof.txt exactly as the skill requires, run verify.py '
        'with exec_command, and finish with the skill-required completion marker. Do not delegate and do '
        'not merely describe the changes.', timeout=360)
    trace = Trace()
    merge_trace(trace, edit)
    meta = {'skill_and_edit': edit_meta}
    local = subprocess.run([sys.executable, 'verify.py'], cwd=workspace, text=True, encoding='utf-8',
                           stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=20)
    proof = (workspace / 'proof.txt').read_text(encoding='utf-8') if (workspace / 'proof.txt').is_file() else ''
    protected = all(sha((workspace / name).read_bytes()) == digest for name, digest in before.items())
    checks = {
        'skill_process_succeeded': edit_meta['returncode'] == 0,
        'turn_completed': trace.turn_completed == 1,
        'native_reasoning_observed': (trace.items['reasoning'] > 0
            or trace.usage['reasoning_output_tokens'] > 0),
        'file_change_observed': trace.items['file_change'] > 0,
        'command_execution_observed': trace.items['command_execution'] > 0,
        'skill_marker_written': 'MONEY-SKILL-LOADED' in proof,
        'independent_fixture_passed': local.returncode == 0 and 'VERIFIED: 11' in local.stdout,
        'implementation_changed': sha((workspace / 'price.py').read_bytes()) != original_price,
        'completion_marker_received': 'CODEX-WORKFLOW-OK' in trace.markers,
        'protected_fixtures_unchanged': protected,
    }
    return checks, trace, meta


def run_subagent(runner, workspace):
    child_workspace = workspace / 'subagent-fixture'
    child_workspace.mkdir()
    (child_workspace / '.git').mkdir()
    nonce = 'child-' + secrets.token_hex(12)
    (child_workspace / 'child.txt').write_text(nonce + '\n', encoding='ascii')
    (child_workspace / 'AGENTS.md').write_text(
        'Isolated subagent acceptance fixture. Only a spawned child may read child.txt and create '
        'child-proof.txt. The parent must not use file or shell tools. No network or configuration changes.\n',
        encoding='utf-8')
    subagent_home = runner.home / 'subagent-home'
    subagent_home.mkdir()
    phase_runner = CodexRunner(
        runner.codex, subagent_home, child_workspace, runner.gateway_base,
        runner.model, runner.reasoning, runner.env['UART2LLM_CLIENT_API_KEY'],
        multi_agent_version='v1')
    before = {name: sha((child_workspace / name).read_bytes())
              for name in ('child.txt', 'AGENTS.md')}
    trace, meta = phase_runner.run(
        'Call multi_agent_v1.spawn_agent exactly once with fork_context=false. In its message, require the '
        'child to read child.txt using exec_command, create child-proof.txt with '
        'apply_patch containing exactly the value read, and then finish. Wait for that same child until it '
        'finishes; if a wait times out, wait again for the existing child and never spawn a replacement. '
        'The parent must not use file or '
        'shell tools, must not read child.txt or create child-proof.txt, and must not guess or print the value.',
        timeout=300, enable_agents=True)
    child_proof = ((child_workspace / 'child-proof.txt').read_text(encoding='utf-8')
                   if (child_workspace / 'child-proof.txt').is_file() else '')
    checks = {
        'process_succeeded': meta['returncode'] == 0 and not meta['timed_out'],
        'turn_completed': trace.turn_completed == 1 and trace.turn_failed == 0,
        'child_nonce_written': child_proof.strip() == nonce,
        'parent_no_file_or_command_items': all(trace.items[name] == 0 and trace.item_started[name] == 0
            for name in ('command_execution', 'file_change')),
        'protected_fixtures_unchanged': all(
            sha((child_workspace / name).read_bytes()) == digest for name, digest in before.items()),
    }
    meta['exec_json_spawn_completion_observed'] = completed_spawn_exactly_once(trace)
    return checks, trace, meta


def run_plan(runner, workspace):
    before = {path.relative_to(workspace).as_posix(): sha(path.read_bytes())
              for path in workspace.rglob('*') if path.is_file()}
    trace = AppServerTrace()
    client = AppServerClient(runner)
    process_meta = {}
    phase_error = None
    try:
        client.request('initialize', {
            'clientInfo': {'name': 'uart2llm-native-acceptance', 'version': '1.0.0'},
            'capabilities': {'experimentalApi': True}}, trace)
        client.send({'method': 'initialized', 'params': {}})
        thread = client.request('thread/start', {
            'cwd': str(workspace), 'model': runner.model, 'modelProvider': 'uart2llm',
            'ephemeral': True}, trace)
        thread_id = (thread.get('thread') or {}).get('id')
        if not isinstance(thread_id, str):
            raise RuntimeError('app_server_thread_id_missing')
        turn = client.request('turn/start', {
            'threadId': thread_id,
            'input': [{'type': 'text', 'text':
                'Plan how to inspect requirements.md and repair price.py, without using tools or changing files. '
                'Return exactly one final <proposed_plan> block containing three concise numbered steps and '
                'CODEX-PLAN-MODE-OK, then close the block. Do not put any text outside that block.'}],
            'collaborationMode': {'mode': 'plan', 'settings': {
                'model': runner.model, 'reasoning_effort': runner.reasoning,
                'developer_instructions':
                    'You are in Plan mode. Do not call update_plan or any other tool. Respond with exactly '
                    'one non-empty Markdown plan enclosed by <proposed_plan> and </proposed_plan>, with each '
                    'tag on its own line and no text outside the block.'}}}, trace)
        turn_id = (turn.get('turn') or {}).get('id')
        if not isinstance(turn_id, str):
            raise RuntimeError('app_server_turn_id_missing')
        client.wait_turn(trace, turn_id)
    except Exception as error:
        phase_error = safe_error(error)
    finally:
        process_meta = client.close()
    after = {path.relative_to(workspace).as_posix(): sha(path.read_bytes())
             for path in workspace.rglob('*') if path.is_file()}
    execution_types = ('commandExecution', 'fileChange', 'dynamicToolCall', 'mcpToolCall')
    execution_items = sum(trace.completed_items[name] + trace.started_items[name]
                          for name in execution_types)
    checks = {
        'app_server_process_succeeded': process_meta.get('returncode') == 0,
        'plan_collaboration_mode_requested': True,
        'plan_turn_completed': trace.turn_statuses['completed'] == 1,
        'exactly_one_completed_plan_item_observed': trace.completed_items['plan'] == 1,
        'plan_completion_marker_received': 'CODEX-PLAN-MODE-OK' in trace.plan_markers,
        'no_execution_or_file_change_items': execution_items == 0,
        'workspace_unchanged': before == after,
        'no_rpc_errors': not trace.rpc_error_codes,
        'no_phase_error': phase_error is None,
    }
    process_meta['collaboration_mode'] = 'plan'
    process_meta['completed_plan_items'] = trace.completed_items['plan']
    if phase_error is not None:
        process_meta['error'] = phase_error
    return checks, trace, process_meta


def run_cancel(runner, management):
    before = management.get('metrics')
    process = runner.start('Write a very detailed numbered analysis with at least 4000 words, then finish with '
                           'CODEX-SMOKE-OK. Do not use tools.')
    trace = Trace()
    lines = queue.Queue()
    stderr_parts = []

    def reader():
        for line in process.stdout:
            lines.put(line)
        lines.put(None)

    thread = threading.Thread(target=reader, daemon=True)
    stderr_thread = threading.Thread(
        target=lambda: stderr_parts.extend(process.stderr), daemon=True)
    thread.start()
    stderr_thread.start()
    observed_active = False
    deadline = time.monotonic() + 120
    while time.monotonic() < deadline and process.poll() is None:
        try:
            line = lines.get(timeout=0.1)
            if line is not None:
                trace.consume_line(line)
        except queue.Empty:
            pass
        try:
            observed_active = observed_active or management.get('metrics').get('active', 0) > 0
        except Exception:
            pass
        if observed_active and trace.events['turn.started'] > 0:
            break
    was_running = process.poll() is None
    if was_running:
        terminate_owned_process_tree(process, timeout=10)
    thread.join(timeout=5)
    stderr_thread.join(timeout=5)
    while not lines.empty():
        line = lines.get_nowait()
        if line is not None:
            trace.consume_line(line)
    stderr = ''.join(stderr_parts)
    after_cancel = management.wait_idle()
    follow, follow_meta = runner.run('Reply exactly CODEX-CANCEL-FOLLOWUP-OK. Do not use tools.')
    after = management.wait_idle()
    before_responses = before.get('protocols', {}).get('responses', {})
    after_responses = after.get('protocols', {}).get('responses', {})
    delta_cancelled = after_responses.get('cancelled', 0) - before_responses.get('cancelled', 0)
    checks = {
        'client_was_cancelled_while_running': was_running,
        'responses_request_was_active': observed_active,
        'gateway_recorded_cancellation': delta_cancelled >= 1,
        'gateway_drained_after_cancel': after_cancel.get('active') == 0,
        'followup_turn_succeeded': successful(follow, follow_meta, 'CODEX-CANCEL-FOLLOWUP-OK'),
        'gateway_idle_after_followup': after.get('active') == 0,
    }
    meta = {'cancel_returncode': process.returncode, 'stderr_bytes': len(stderr.encode()),
            'stderr_sha256': sha(stderr.encode()), 'responses_cancelled_delta': delta_cancelled,
            'followup': follow_meta}
    trace.events.update(follow.events); trace.items.update(follow.items)
    trace.item_started.update(follow.item_started); trace.markers.update(follow.markers)
    trace.collaboration.update(follow.collaboration)
    trace.collaboration_started.update(follow.collaboration_started)
    trace.exact_messages.update(follow.exact_messages); trace.plan_updates.extend(follow.plan_updates)
    trace.error_statuses.update(follow.error_statuses); trace.error_endpoints.update(follow.error_endpoints)
    trace.thread_ids.extend(follow.thread_ids); trace.turn_completed += follow.turn_completed
    trace.turn_failed += follow.turn_failed; trace.usage.update(follow.usage)
    return checks, trace, meta


def capture_multiturn_nonce(runner, nonce, thread_id):
    output = runner.home / 'multiturn-last.txt'
    command = runner.resume_command(thread_id)
    command.extend(['-o', str(output),
                    'Reply exactly CODEX-MULTITURN-OK followed by a space and the nonce from the prior turn. Do not use tools.'])
    completed, timed_out = run_owned_process(
        command, cwd=runner.workspace, env=runner.env, timeout=420)
    trace = Trace()
    for line in completed.stdout.splitlines(): trace.consume_line(line)
    text = output.read_text(encoding='utf-8') if output.is_file() else ''
    expected = 'CODEX-MULTITURN-OK ' + nonce
    return trace, {'returncode': completed.returncode, 'timed_out': timed_out,
                   'stderr_bytes': len(completed.stderr.encode()),
                   'stderr_sha256': sha(completed.stderr.encode()),
                   'stderr_categories': stderr_categories(completed.stderr)}, text.strip() == expected


def run_multiturn(runner):
    nonce = 'memory-' + secrets.token_hex(12)
    first, first_meta = runner.run('Remember this synthetic nonce for the next turn: ' + nonce +
        '. Reply exactly CODEX-MULTITURN-FIRST. Do not use tools.', ephemeral=False)
    thread_id = first.thread_ids[-1] if first.thread_ids else None
    if thread_id:
        second, second_meta, recalled = capture_multiturn_nonce(runner, nonce, thread_id)
    else:
        second, second_meta, recalled = Trace(), {'returncode': -1}, False
    checks = {'first_turn_succeeded': successful(first, first_meta, 'CODEX-MULTITURN-FIRST'),
        'thread_id_observed': thread_id is not None, 'resume_process_succeeded': second_meta['returncode'] == 0,
        'resumed_turn_completed': second.turn_completed == 1,
        'same_thread_resumed': bool(thread_id and thread_id in second.thread_ids),
        'prior_nonce_recalled': recalled, 'completion_marker_received': 'CODEX-MULTITURN-OK' in second.markers}
    first.events.update(second.events); first.items.update(second.items); first.item_started.update(second.item_started)
    first.collaboration.update(second.collaboration)
    first.collaboration_started.update(second.collaboration_started)
    first.exact_messages.update(second.exact_messages); first.plan_updates.extend(second.plan_updates)
    first.error_statuses.update(second.error_statuses); first.error_endpoints.update(second.error_endpoints)
    first.markers.update(second.markers); first.thread_ids.extend(second.thread_ids)
    first.turn_completed += second.turn_completed; first.turn_failed += second.turn_failed; first.usage.update(second.usage)
    return checks, first, {'first': first_meta, 'second': second_meta}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--phase', choices=PHASES + ('suite', 'all'), default='smoke')
    parser.add_argument('--report', required=True, type=Path)
    parser.add_argument('--gateway-base', default='http://127.0.0.1:8765')
    parser.add_argument('--admin-base', default='http://127.0.0.1:8766')
    parser.add_argument('--runtime', type=Path, default=ROOT/'dist/release/uart2llm-agent-windows-x64.exe')
    parser.add_argument('--data-dir', type=Path)
    parser.add_argument('--codex-bin', type=Path)
    parser.add_argument('--model', choices=['deepseek-flash', 'deepseek-v4-pro'], default='deepseek-flash')
    parser.add_argument('--reasoning', choices=['low', 'high', 'max'], default='high')
    parser.add_argument('--observe-responses', action='store_true',
                        help='record redacted request tool shapes and streamed tool call names')
    args = parser.parse_args()
    if args.report.exists(): parser.error('preserve existing report; choose a new path')
    if not valid_loopback(args.gateway_base): parser.error('--gateway-base must be loopback HTTP with an explicit port')
    report = {'client': 'installed Codex CLI', 'phase': args.phase, 'model': args.model,
              'transport': 'OpenAI Responses HTTP/SSE', 'started_utc': datetime.now(timezone.utc).isoformat(),
              'full_feature_acceptance': False, 'checks': {}, 'phases': {}, 'passed': False,
              'plan_coverage': {'transport': 'Codex app-server stdio JSON-RPC',
                  'mode_field': 'turn/start collaborationMode=plan'}}
    observer = None
    subagent_observer_summary = None
    try:
        codex = (args.codex_bin or default_codex()).resolve()
        report['client_version'] = subprocess.check_output([str(codex), '--version'], text=True, encoding='utf-8',
                                                           stderr=subprocess.DEVNULL).strip()
        api_token = read_token(args.runtime, args.data_dir, 'api')
        admin_token = read_token(args.runtime, args.data_dir, 'admin')
        management = Management(args.admin_base, admin_token)
        before = management.get('metrics')
        if before.get('active') != 0:
            raise RuntimeError('gateway must be idle before isolated Codex acceptance')
        if args.observe_responses or args.phase in ('subagent', 'suite', 'all'):
            observer = ResponsesObserver(args.gateway_base)
        with tempfile.TemporaryDirectory(prefix='uart2llm-codex-home-') as home_name:
            home = Path(home_name)
            workspace = ROOT / '.local/codex-acceptance' / (datetime.now().strftime('%Y%m%d-%H%M%S') + '-' + secrets.token_hex(4))
            nonce = prepare_workspace(workspace, home)
            runner = CodexRunner(codex, home, workspace,
                                 observer.base if observer else args.gateway_base,
                                 args.model, args.reasoning, api_token)
            report['model_catalog'] = runner.catalog
            selected = (CLI_PHASES if args.phase == 'suite' else PHASES if args.phase == 'all'
                        else (args.phase,))
            for phase in selected:
                if phase == 'subagent' and observer:
                    observer.reset_observations()
                if phase == 'smoke': checks, trace, meta = run_smoke(runner)
                elif phase == 'reasoning': checks, trace, meta = run_reasoning(runner)
                elif phase == 'workflow': checks, trace, meta = run_workflow(runner, workspace)
                elif phase == 'subagent': checks, trace, meta = run_subagent(runner, workspace)
                elif phase == 'multiturn': checks, trace, meta = run_multiturn(runner)
                elif phase == 'cancel': checks, trace, meta = run_cancel(runner, management)
                else: checks, trace, meta = run_plan(runner, workspace)
                report['phases'][phase] = {'checks': checks, 'trace': trace.summary(), 'process': meta,
                                           'passed': bool(checks) and all(checks.values())}
                report['checks'][phase + '_passed'] = report['phases'][phase]['passed']
                if phase == 'subagent' and observer:
                    subagent_observer_summary = observer.summary()
            after = management.wait_idle()
            before_protocol = before.get('protocols', {}).get('responses', {})
            after_protocol = after.get('protocols', {}).get('responses', {})
            delta = {key: after_protocol.get(key, 0) - before_protocol.get(key, 0)
                     for key in ('requests', 'completed', 'succeeded', 'failed', 'outcome_unknown',
                                 'cancelled', 'rejected',
                                 'generations', 'usage_reported', 'stream_errors', 'stream_incomplete',
                                 'terminal_unobserved')}
            report['responses'] = {'delta': delta, 'last_status': after_protocol.get('last_status'),
                                   'last_model': after_protocol.get('last_model')}
            report['checks']['responses_requests_observed'] = delta['requests'] > 0
            report['checks']['responses_generations_observed'] = delta['generations'] > 0
            report['checks']['latest_gateway_model_matches'] = (delta['requests'] > 0
                and after_protocol.get('last_model') == args.model)
            report['checks']['gateway_idle_after_run'] = after.get('active') == 0
            report['checks']['no_rejected_responses'] = delta['rejected'] == 0
            if args.phase == 'cancel':
                report['checks']['only_intentional_response_failure'] = (
                    delta['cancelled'] == 1 and delta['failed'] == delta['cancelled']
                    and delta['outcome_unknown'] == 0
                    and delta['stream_errors'] == 0 and delta['stream_incomplete'] == 0
                    and delta['terminal_unobserved'] == 0)
            elif args.phase in ('suite', 'all'):
                report['checks']['only_intentional_response_failure'] = (
                    delta['cancelled'] == 1 and delta['failed'] == delta['cancelled']
                    and delta['outcome_unknown'] == 0
                    and delta['stream_errors'] == 0 and delta['stream_incomplete'] == 0
                    and delta['terminal_unobserved'] == 0)
            else:
                report['checks']['all_responses_completed_cleanly'] = (
                    delta['failed'] == 0 and delta['cancelled'] == 0
                    and delta['outcome_unknown'] == 0
                    and delta['stream_errors'] == 0 and delta['stream_incomplete'] == 0
                    and delta['terminal_unobserved'] == 0)
            report['workspace'] = str(workspace)
    except Exception as error:
        report['error'] = safe_error(error)
    finally:
        if observer:
            observer.close()
            observer_summary = observer.summary()
            report['responses_observer'] = observer_summary
            subagent = report.get('phases', {}).get('subagent')
            if subagent:
                phase_summary = subagent_observer_summary or observer_summary
                report['subagent_responses_observer'] = phase_summary
                evidence = subagent_observer_evidence(phase_summary)
                subagent['observer_evidence'] = evidence
                subagent['checks']['observer_spawn_succeeded_exactly_once'] = (
                    evidence['spawn_calls'] == 1 and evidence['successful_spawn_calls'] == 1
                    and not evidence['failed_spawn_results'])
                subagent['checks']['observer_v1_schema_only'] = evidence['v1_schema_only']
                subagent['checks']['observer_normal_wait_result_observed'] = (
                    evidence['normal_wait_result_observed'])
                subagent['passed'] = bool(subagent['checks']) and all(subagent['checks'].values())
                report['checks']['subagent_passed'] = subagent['passed']
    report['finished_utc'] = datetime.now(timezone.utc).isoformat()
    report['passed'] = bool(report['checks']) and all(report['checks'].values()) and 'error' not in report
    report['full_feature_acceptance'] = args.phase == 'all' and report['passed']
    args.report.parent.mkdir(parents=True, exist_ok=True)
    args.report.write_text(json.dumps(report, ensure_ascii=False, indent=2) + '\n', encoding='utf-8')
    print(json.dumps({'phase': args.phase, 'passed': report['passed'], 'checks': report['checks'],
                      'error': report.get('error'), 'report': str(args.report)}, ensure_ascii=True))
    return 0 if report['passed'] else 1


if __name__ == '__main__':
    raise SystemExit(main())
