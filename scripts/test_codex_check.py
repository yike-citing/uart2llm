"""Offline regression checks for the isolated Codex acceptance runner."""
import importlib.util
import http.client
import http.server
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from unittest.mock import patch


spec = importlib.util.spec_from_file_location('codex_check', Path(__file__).with_name('codex-check.py'))
runner = importlib.util.module_from_spec(spec)
spec.loader.exec_module(runner)


class TraceTests(unittest.TestCase):
    def test_exact_message_and_completed_collaboration_are_structured(self):
        trace = runner.Trace()
        events = [
            {'type': 'thread.started', 'thread_id': 'synthetic-thread'},
            {'type': 'item.started', 'item': {'type': 'collab_tool_call', 'tool': 'spawn_agent'}},
            {'type': 'item.completed', 'item': {
                'type': 'collab_tool_call', 'tool': 'spawn_agent', 'status': 'completed'}},
            {'type': 'item.completed', 'item': {'type': 'agent_message', 'text': 'CODEX-SMOKE-OK'}},
            {'type': 'turn.completed', 'usage': {'reasoning_output_tokens': 7}},
        ]
        for event in events:
            self.assertTrue(trace.consume_line(json.dumps(event)))
        result = trace.summary()
        self.assertEqual(result['exact_messages'], {'CODEX-SMOKE-OK': 1})
        self.assertEqual(result['collaboration_started'], {'spawn_agent': 1})
        self.assertEqual(result['collaboration'], {'spawn_agent:completed': 1})
        self.assertEqual(result['usage']['reasoning_output_tokens'], 7)
        self.assertTrue(runner.completed_spawn_exactly_once(trace))

    def test_refusal_containing_marker_is_not_exact_success(self):
        trace = runner.Trace()
        trace.consume_line(json.dumps({'type': 'item.completed', 'item': {
            'type': 'agent_message', 'text': 'I cannot comply. CODEX-SMOKE-OK'}}))
        self.assertIn('CODEX-SMOKE-OK', trace.markers)
        self.assertEqual(trace.exact_messages['CODEX-SMOKE-OK'], 0)

    def test_started_agent_message_never_counts_as_completed_output(self):
        trace = runner.Trace()
        trace.consume_line(json.dumps({'type': 'item.started', 'item': {
            'type': 'agent_message', 'text': 'CODEX-SMOKE-OK'}}))
        trace.consume_line(json.dumps({'type': 'item.completed', 'item': {
            'type': 'agent_message', 'text': 'different final text'}}))
        self.assertEqual(trace.exact_messages['CODEX-SMOKE-OK'], 0)
        self.assertNotIn('CODEX-SMOKE-OK', trace.markers)

    def test_identical_started_and_completed_message_counts_once(self):
        trace = runner.Trace()
        event = {'item': {'type': 'agent_message', 'text': 'CODEX-SMOKE-OK'}}
        trace.consume_line(json.dumps({'type': 'item.started', **event}))
        trace.consume_line(json.dumps({'type': 'item.completed', **event}))
        self.assertEqual(trace.exact_messages['CODEX-SMOKE-OK'], 1)

    def test_started_unfinished_tool_is_activity(self):
        trace = runner.Trace()
        trace.consume_line(json.dumps({'type': 'item.started', 'item': {
            'type': 'command_execution', 'command': 'synthetic'}}))
        self.assertFalse(runner.no_tool_activity(trace))

    def test_failed_or_missing_spawn_completion_is_rejected(self):
        trace = runner.Trace()
        trace.consume_line(json.dumps({'type': 'item.started', 'item': {
            'type': 'collab_tool_call', 'tool': 'spawn_agent'}}))
        trace.consume_line(json.dumps({'type': 'item.completed', 'item': {
            'type': 'collab_tool_call', 'tool': 'spawn_agent', 'status': 'failed'}}))
        self.assertFalse(runner.completed_spawn_exactly_once(trace))

    def test_unfinished_final_plan_is_rejected(self):
        trace = runner.Trace()
        trace.consume_line(json.dumps({'type': 'item.completed', 'item': {'type': 'plan_update',
            'plan': [{'step': 'one', 'status': 'completed'}, {'step': 'two', 'status': 'in_progress'}]}}))
        self.assertFalse(runner.final_plan_completed(trace))
        trace.consume_line(json.dumps({'type': 'item.completed', 'item': {'type': 'plan_update',
            'plan': [{'step': 'one', 'status': 'completed'}, {'step': 'two', 'status': 'completed'}]}}))
        self.assertTrue(runner.final_plan_completed(trace))

    def test_error_summary_retains_status_and_path_without_body_or_host(self):
        trace = runner.Trace()
        trace.consume_line(json.dumps({'type': 'error', 'message':
            'unexpected status 502 Bad Gateway: private body, url: http://127.0.0.1:18765/v1/responses'}))
        result = trace.summary()
        self.assertEqual(result['error_statuses'], {'502': 1})
        self.assertEqual(result['error_endpoints'], {'/v1/responses': 1})
        self.assertNotIn('private body', json.dumps(result))
        self.assertNotIn('18765', json.dumps(result))

    def test_error_endpoint_drops_query_and_fragment(self):
        trace = runner.Trace()
        trace.consume_line(json.dumps({'type': 'error', 'message':
            'status 502, url: http://127.0.0.1:18765/v1/responses?api_key=secret#fragment'}))
        result = trace.summary()
        self.assertEqual(result['error_endpoints'], {'/v1/responses': 1})
        serialized = json.dumps(result)
        self.assertNotIn('secret', serialized)
        self.assertNotIn('api_key', serialized)

    def test_app_server_trace_records_plan_without_message_bodies(self):
        trace = runner.AppServerTrace()
        trace.consume({'method': 'item/started', 'params': {'item': {'type': 'plan'}}})
        trace.consume({'method': 'item/completed', 'params': {'item': {
            'type': 'plan', 'text': '1. Inspect\n2. Repair\n3. Verify\nCODEX-PLAN-MODE-OK'}}})
        trace.consume({'method': 'turn/completed', 'params': {'turn': {
            'id': 'synthetic-turn', 'status': 'completed', 'items': []}}})
        summary = trace.summary()
        self.assertEqual(summary['started_items'], {'plan': 1})
        self.assertEqual(summary['completed_items'], {'plan': 1})
        self.assertEqual(summary['turn_statuses'], {'completed': 1})
        self.assertEqual(summary['markers'], ['CODEX-PLAN-MODE-OK'])
        self.assertEqual(summary['plan_markers'], ['CODEX-PLAN-MODE-OK'])
        self.assertNotIn('Inspect', json.dumps(summary))
        self.assertIn('synthetic-turn', trace.completed_turn_ids)


class IsolationTests(unittest.TestCase):
    def test_owned_process_timeout_kills_descendant_with_inherited_output(self):
        with tempfile.TemporaryDirectory() as directory:
            sentinel = Path(directory) / 'descendant-survived'
            child = (
                'import pathlib,time; time.sleep(0.8); '
                f'pathlib.Path({str(sentinel)!r}).write_text("survived", encoding="ascii")'
            )
            parent = (
                'import subprocess,sys,time; '
                f'subprocess.Popen([sys.executable,"-c",{child!r}]); '
                'print("parent-started", flush=True); time.sleep(30)'
            )
            started = time.monotonic()
            completed, timed_out = runner.run_owned_process(
                [sys.executable, '-c', parent], cwd=directory,
                env=os.environ.copy(), timeout=0.2)
            elapsed = time.monotonic() - started
            time.sleep(1)
            self.assertTrue(timed_out)
            self.assertEqual(completed.returncode, -1)
            self.assertIn('parent-started', completed.stdout)
            self.assertLess(elapsed, 8)
            self.assertFalse(sentinel.exists())

    def test_cancel_terminates_the_owned_process_tree_immediately(self):
        event = json.dumps({'type': 'turn.started'}) + '\n'

        class Process:
            stdout = [event]
            stderr = []
            returncode = None

            def poll(self):
                return self.returncode

            def terminate(self):
                raise AssertionError('cancel must terminate the owned tree, not only its root')

        process = Process()

        class FakeRunner:
            def start(self, _prompt):
                return process

            def run(self, _prompt):
                return runner.Trace(), {'returncode': 0, 'timed_out': False,
                                        'stderr_bytes': 0, 'stderr_sha256': '',
                                        'stderr_categories': []}

        metrics = {'active': 1, 'protocols': {'responses': {}}}

        class Management:
            def get(self, _resource):
                return metrics

            def wait_idle(self):
                return {'active': 0, 'protocols': {'responses': {'cancelled': 1, 'failed': 1}}}

        def terminate_tree(target, timeout=5):
            self.assertIs(target, process)
            self.assertEqual(timeout, 10)
            target.returncode = -1

        with patch.object(runner, 'terminate_owned_process_tree', side_effect=terminate_tree) as terminate:
            checks, _trace, _meta = runner.run_cancel(FakeRunner(), Management())
        terminate.assert_called_once_with(process, timeout=10)
        self.assertTrue(checks['client_was_cancelled_while_running'])

    def test_observer_close_is_bounded_with_upstream_waiting_for_headers(self):
        request_started = threading.Event()
        release = threading.Event()

        class HangingHandler(http.server.BaseHTTPRequestHandler):
            def log_message(self, _format, *_args):
                return

            def do_POST(self):
                self.rfile.read(int(self.headers.get('Content-Length', '0')))
                request_started.set()
                release.wait(10)

        class DaemonServer(http.server.ThreadingHTTPServer):
            daemon_threads = True
            block_on_close = False

        upstream = DaemonServer(('127.0.0.1', 0), HangingHandler)
        upstream_thread = threading.Thread(target=upstream.serve_forever, daemon=True)
        upstream_thread.start()
        observer = runner.ResponsesObserver(
            f'http://127.0.0.1:{upstream.server_port}')

        def request():
            connection = http.client.HTTPConnection('127.0.0.1', observer.server.server_port, timeout=5)
            try:
                connection.request('POST', '/v1/responses', body=b'{}',
                                   headers={'Content-Length': '2'})
                connection.getresponse()
            except (OSError, http.client.HTTPException):
                pass
            finally:
                connection.close()

        client = threading.Thread(target=request, daemon=True)
        client.start()
        self.assertTrue(request_started.wait(2))
        started = time.monotonic()
        observer.close()
        self.assertLess(time.monotonic() - started, 2)
        release.set()
        upstream.shutdown()
        upstream.server_close()
        upstream_thread.join(timeout=2)

    def test_observer_preserves_normal_sse_and_evidence(self):
        event = {'type': 'response.output_item.done', 'item': {
            'type': 'function_call', 'call_id': 'synthetic-call',
            'name': 'spawn_agent', 'namespace': 'collaboration',
            'arguments': json.dumps({'task_name': 'fixture'})}}
        wire = ('data: ' + json.dumps(event) + '\n\n').encode()

        class SSEHandler(http.server.BaseHTTPRequestHandler):
            def log_message(self, _format, *_args):
                return

            def do_POST(self):
                self.rfile.read(int(self.headers.get('Content-Length', '0')))
                self.send_response(200)
                self.send_header('Content-Type', 'text/event-stream')
                self.send_header('Content-Length', str(len(wire)))
                self.end_headers()
                self.wfile.write(wire)

        class DaemonServer(http.server.ThreadingHTTPServer):
            daemon_threads = True

        upstream = DaemonServer(('127.0.0.1', 0), SSEHandler)
        upstream_thread = threading.Thread(target=upstream.serve_forever, daemon=True)
        upstream_thread.start()
        observer = runner.ResponsesObserver(f'http://127.0.0.1:{upstream.server_port}')
        connection = http.client.HTTPConnection('127.0.0.1', observer.server.server_port, timeout=5)
        request_body = json.dumps({'tools': [{'type': 'namespace', 'name': 'collaboration',
            'tools': [{'name': 'spawn_agent', 'parameters': {'type': 'object',
                'properties': {'task_name': {'type': 'string'}}}}]}]}).encode()
        try:
            connection.request('POST', '/v1/responses', body=request_body,
                               headers={'Content-Length': str(len(request_body))})
            response = connection.getresponse()
            self.assertEqual(response.status, 200)
            self.assertEqual(response.read(), wire)
        finally:
            connection.close()
            observer.close()
            upstream.shutdown()
            upstream.server_close()
            upstream_thread.join(timeout=2)
        summary = observer.summary()
        self.assertEqual(summary['statuses'], {'200': 1})
        self.assertEqual(summary['request_count'], 1)
        self.assertEqual(summary['output_calls'][0]['name'], 'spawn_agent')

    def test_child_environment_drops_desktop_codex_state(self):
        with patch.dict(os.environ, {'CODEX_THREAD_ID': 'private', 'CODEX_SHELL': '1',
                                     'OPENAI_API_KEY': 'private', 'GITHUB_TOKEN': 'private',
                                     'AWS_SECRET_ACCESS_KEY': 'private', 'KEEP_ME': 'no',
                                     'PATH': 'synthetic-path', 'TEMP': 'synthetic-temp'}, clear=True):
            result = runner.child_env(Path('isolated-home'), 'synthetic-token')
        self.assertNotIn('CODEX_THREAD_ID', result)
        self.assertNotIn('CODEX_SHELL', result)
        self.assertEqual(result['CODEX_HOME'], 'isolated-home')
        self.assertNotIn('OPENAI_API_KEY', result)
        self.assertNotIn('GITHUB_TOKEN', result)
        self.assertNotIn('AWS_SECRET_ACCESS_KEY', result)
        self.assertNotIn('KEEP_ME', result)
        self.assertEqual(result['PATH'], 'synthetic-path')
        self.assertEqual(result['TEMP'], 'synthetic-temp')
        self.assertEqual(result['NO_PROXY'], '127.0.0.1,localhost')

    def test_catalog_uses_deepseek_official_tool_shape(self):
        source = {'models': [{'slug': runner.MODEL_TEMPLATE, 'model_messages': {},
                              'base_instructions': 'synthetic'}]}
        with tempfile.TemporaryDirectory() as directory:
            destination = Path(directory) / 'models.json'
            with patch.object(runner.subprocess, 'check_output', return_value=json.dumps(source)):
                summary = runner.build_catalog(Path('codex'), {}, destination, 'deepseek-flash')
            model = json.loads(destination.read_text(encoding='utf-8'))['models'][0]
        self.assertEqual(model['shell_type'], 'shell_command')
        self.assertEqual(model['apply_patch_tool_type'], 'freeform')
        self.assertEqual(model['multi_agent_version'], 'v2')
        self.assertFalse(model['prefer_websockets'])
        self.assertFalse(model['supports_search_tool'])
        self.assertEqual(model['experimental_supported_tools'], [])
        self.assertEqual(summary['metadata_source'],
                         'DeepSeek official Codex catalog fields over installed instructions')

    def test_app_server_command_uses_isolated_strict_stdio_transport(self):
        instance = object.__new__(runner.CodexRunner)
        instance.codex = Path('codex')
        instance.config = ['model_provider="uart2llm"']
        command = instance.app_server_command()
        self.assertEqual(command[:4], ['codex', 'app-server', '--stdio', '--strict-config'])
        self.assertEqual(command[4:], ['-c', 'model_provider="uart2llm"'])

    def test_resume_command_only_uses_resume_supported_options(self):
        instance = object.__new__(runner.CodexRunner)
        instance.codex = Path('codex')
        instance.model = 'deepseek-flash'
        instance.config = ['model_provider="uart2llm"']
        command = instance.resume_command('synthetic-thread')
        self.assertEqual(command[:4], ['codex', 'exec', 'resume', 'synthetic-thread'])
        self.assertNotIn('--color', command)
        self.assertNotIn('-C', command)
        self.assertNotIn('-s', command)

    def test_only_explicit_loopback_http_bases_are_valid(self):
        self.assertTrue(runner.valid_loopback('http://127.0.0.1:18765'))
        self.assertTrue(runner.valid_loopback('http://localhost:18765'))
        for value in ('https://127.0.0.1:18765', 'http://127.0.0.1',
                      'http://example.com:18765', 'http://127.0.0.1:18765/path'):
            self.assertFalse(runner.valid_loopback(value), value)

    def test_observer_retains_only_tool_schema_and_call_shapes(self):
        observer = object.__new__(runner.ResponsesObserver)
        observer.lock = __import__('threading').Lock()
        observer.request_count = 0
        observer.tool_shapes = []
        observer.output_calls = []
        observer.tool_result_inputs = runner.Counter()
        observer.tool_results = {}
        observer.call_tools = {}
        observer.call_argument_values = {}
        observer.request_result_hashes = {}
        observer.next_context_id = 1
        observer.statuses = runner.Counter()
        observer.allowed_tool_names = set()
        observer.top_level_tools = set()
        observer.namespace_members = {}
        observer.allowed_argument_keys = {}
        observer.argument_schemas = {}
        request = {'input': [{'type': 'function_call_output', 'output': 'private result'}],
                   'tools': [{'type': 'namespace', 'name': 'collaboration', 'tools': [
                       {'name': 'spawn_agent', 'description': 'private prompt', 'parameters': {
                           'type': 'object', 'properties': {'task_name': {'type': 'string'}}}},
                       {'name': 'wait'}]}],
                   'metadata': {'secret': 'must-not-survive'}}
        observer.observe_request(json.dumps(request).encode())
        event = {'type': 'response.output_item.done', 'item': {'type': 'function_call',
            'name': 'spawn_agent', 'namespace': 'collaboration', 'arguments': json.dumps({
                'task_name': 'private-model', 'synthetic_secret_key': 'private prompt'})}}
        observer.observe_response_line(('data: ' + json.dumps(event) + '\n').encode())
        unsafe = {'type': 'response.output_item.done', 'item': {'type': 'function_call',
            'name': 'SYNTHETIC_SECRET_NAME', 'namespace': 'SYNTHETIC_SECRET_NAMESPACE',
            'arguments': json.dumps({'SYNTHETIC_SECRET_KEY': 'SYNTHETIC_SECRET_VALUE'})}}
        observer.observe_response_line(('data: ' + json.dumps(unsafe) + '\n').encode())
        summary = observer.summary()
        self.assertEqual([member['name'] for member in
                          summary['distinct_tool_shapes'][0][0]['members']], ['spawn_agent', 'wait'])
        self.assertTrue(summary['output_calls'][0]['namespace_matches_advertised'])
        self.assertEqual(summary['output_calls'][0]['name'], 'spawn_agent')
        self.assertEqual(summary['output_calls'][0]['recognized_argument_types'], {'task_name': 'str'})
        self.assertEqual(summary['output_calls'][0]['unrecognized_argument_count'], 1)
        self.assertTrue(summary['output_calls'][0]['arguments_schema_valid'])
        self.assertEqual(summary['output_calls'][1]['name'], 'unrecognized')
        serialized = json.dumps(summary)
        self.assertNotIn('private prompt', serialized)
        self.assertNotIn('private-model', serialized)
        self.assertNotIn('must-not-survive', serialized)
        for secret in ('SYNTHETIC_SECRET_NAME', 'SYNTHETIC_SECRET_NAMESPACE',
                       'SYNTHETIC_SECRET_KEY', 'SYNTHETIC_SECRET_VALUE'):
            self.assertNotIn(secret, serialized)

    def test_observer_redacts_continuation_shape_and_response_error(self):
        observer = object.__new__(runner.ResponsesObserver)
        observer.lock = __import__('threading').Lock()
        observer.request_count = 0
        observer.tool_shapes = []
        observer.output_calls = []
        observer.tool_result_inputs = runner.Counter()
        observer.tool_results = {}
        observer.call_tools = {}
        observer.call_argument_values = {}
        observer.request_result_hashes = {}
        observer.next_context_id = 1
        observer.allowed_tool_names = set()
        observer.top_level_tools = set()
        observer.namespace_members = {}
        observer.allowed_argument_keys = {}
        observer.argument_schemas = {}
        observer.statuses = runner.Counter()
        observer.observe_request(json.dumps({
            'previous_response_id': 'SYNTHETIC_SECRET_RESPONSE_ID',
            'input': [{'type': 'function_call_output', 'call_id': 'secret-call',
                       'output': 'SYNTHETIC_SECRET_OUTPUT'}],
        }).encode())
        event = {'type': 'response.failed', 'response': {'error': {
            'type': 'invalid_request_error', 'code': 'invalid_input',
            'message': 'No tool call found for call_id SYNTHETIC_SECRET_CALL_ID'}}}
        observer.observe_response_line(('data: ' + json.dumps(event) + '\n').encode())
        summary = observer.summary()
        self.assertEqual(summary['distinct_request_shapes'], [{
            'input_types': {'function_call_output': 1}, 'has_previous_response_id': True}])
        self.assertEqual(summary['response_errors'], [{
            'event_type': 'response.failed', 'error_type': 'invalid_request_error',
            'error_code': 'invalid_input', 'message_category': 'orphaned_tool_output', 'count': 1}])
        serialized = json.dumps(summary)
        for secret in ('SYNTHETIC_SECRET_RESPONSE_ID', 'SYNTHETIC_SECRET_OUTPUT',
                       'SYNTHETIC_SECRET_CALL_ID'):
            self.assertNotIn(secret, serialized)

    def test_observer_correlates_one_exact_spawn_success_and_dedupes_history(self):
        observer = object.__new__(runner.ResponsesObserver)
        observer.lock = __import__('threading').Lock()
        observer.request_count = 0
        observer.tool_shapes = []
        observer.output_calls = []
        observer.tool_result_inputs = runner.Counter()
        observer.tool_results = {}
        observer.call_tools = {}
        observer.call_argument_values = {}
        observer.request_result_hashes = {}
        observer.next_context_id = 1
        observer.statuses = runner.Counter()
        observer.allowed_tool_names = set()
        observer.top_level_tools = set()
        observer.namespace_members = {}
        observer.allowed_argument_keys = {}
        observer.argument_schemas = {}
        tools = [{'type': 'namespace', 'name': 'collaboration', 'tools': [
            {'name': 'spawn_agent', 'parameters': {'type': 'object', 'required': ['task_name'],
                'properties': {'task_name': {'type': 'string'}}}},
            {'name': 'wait_agent', 'parameters': {'type': 'object',
                'properties': {'timeout_ms': {'type': 'integer'}}}}]}]
        initial_context = observer.observe_request(json.dumps({'tools': tools, 'input': []}).encode())
        spawn_event = {'type': 'response.output_item.done', 'item': {'type': 'function_call',
            'call_id': 'spawn-call', 'name': 'spawn_agent', 'namespace': 'collaboration',
            'arguments': json.dumps({'task_name': 'fixture'})}}
        observer.observe_response_line(
            ('data: ' + json.dumps(spawn_event) + '\n').encode(), initial_context)
        secret = 'SYNTHETIC_SECRET_RESULT_VALUE'
        history = [
            {'type': 'function_call_output', 'call_id': 'spawn-call',
             'output': json.dumps({'task_name': '/root/fixture', 'nickname': None})},
            {'type': 'function_call_output', 'call_id': 'wait-call',
             'output': json.dumps({'message': 'Wait completed.', 'timed_out': False})},
        ]
        wait_context = observer.observe_request(json.dumps(
            {'tools': tools, 'input': history[:1]}).encode())
        wait_event = {'type': 'response.output_item.done', 'item': {'type': 'function_call',
            'call_id': 'wait-call', 'name': 'wait_agent', 'namespace': 'collaboration',
            'arguments': '{}'}}
        observer.observe_response_line(
            ('data: ' + json.dumps(wait_event) + '\n').encode(), wait_context)
        observer.observe_request(json.dumps({'tools': tools, 'input': history}).encode())
        observer.observe_request(json.dumps({'tools': tools, 'input': history}).encode())
        summary = observer.summary()
        evidence = runner.subagent_observer_evidence(summary)
        self.assertEqual(evidence['spawn_calls'], 1)
        self.assertEqual(evidence['successful_spawn_calls'], 0)
        self.assertFalse(evidence['normal_wait_result_observed'])
        self.assertEqual({result['categories'][0] for result in summary['tool_results']},
                         {'spawn_success', 'wait_completed'})
        self.assertEqual(len(summary['tool_results']), 2)
        self.assertNotIn(secret, json.dumps(summary))

    def test_spawn_success_shape_is_exact(self):
        self.assertIsNotNone(runner.parse_structured_spawn_success(
            json.dumps({'task_name': '/root/fixture', 'nickname': None})))
        self.assertTrue(runner.canonical_spawn_task_matches('fixture', '/root/fixture'))
        self.assertFalse(runner.canonical_spawn_task_matches('fixture', '/root/other'))
        for value in ('success', json.dumps({'task_name': 'fixture', 'extra': 'value'}),
                      json.dumps({'nickname': 'fixture'}),
                      json.dumps({'task_name': ''}), {'task_name': 3}):
            self.assertIsNone(runner.parse_structured_spawn_success(value), value)

    def test_wait_success_shape_rejects_refusal_timeout_and_plain_text(self):
        self.assertTrue(runner.structured_wait_completed(
            json.dumps({'message': 'Wait completed.', 'timed_out': False})))
        for value in ('completed', 'I cannot wait',
                      json.dumps({'message': 'Wait timed out.', 'timed_out': True}),
                      json.dumps({'message': 'Wait completed.', 'timed_out': False, 'extra': 1})):
            self.assertFalse(runner.structured_wait_completed(value), value)

    def test_spawn_result_mismatch_and_conflicting_replay_never_pass(self):
        def observed(result_outputs):
            observer = object.__new__(runner.ResponsesObserver)
            observer.lock = __import__('threading').Lock()
            observer.request_count = 0
            observer.tool_shapes = []
            observer.output_calls = []
            observer.tool_result_inputs = runner.Counter()
            observer.tool_results = {}
            observer.call_tools = {}
            observer.call_argument_values = {}
            observer.request_result_hashes = {}
            observer.next_context_id = 1
            observer.statuses = runner.Counter()
            observer.allowed_tool_names = set()
            observer.top_level_tools = set()
            observer.namespace_members = {}
            observer.allowed_argument_keys = {}
            observer.argument_schemas = {}
            tool = {'type': 'namespace', 'name': 'collaboration', 'tools': [{
                'name': 'spawn_agent', 'parameters': {'type': 'object',
                    'required': ['task_name'], 'properties': {'task_name': {'type': 'string'}}}}]}
            context_id = observer.observe_request(json.dumps({'tools': [tool], 'input': []}).encode())
            event = {'type': 'response.output_item.done', 'item': {'type': 'function_call',
                'call_id': 'same-call', 'name': 'spawn_agent', 'namespace': 'collaboration',
                'arguments': json.dumps({'task_name': 'expected_task'})}}
            observer.observe_response_line(
                ('data: ' + json.dumps(event) + '\n').encode(), context_id)
            for output in result_outputs:
                observer.observe_request(json.dumps({'tools': [tool], 'input': [{
                    'type': 'function_call_output', 'call_id': 'same-call',
                    'output': output}]}).encode())
            return observer.summary()

        mismatch = observed([json.dumps({'task_name': '/root/SYNTHETIC_SECRET_WRONG_TASK'})])
        self.assertEqual(runner.subagent_observer_evidence(mismatch)['successful_spawn_calls'], 0)
        self.assertNotIn('SYNTHETIC_SECRET_WRONG_TASK', json.dumps(mismatch))
        conflict = observed([
            json.dumps({'task_name': '/root/expected_task'}),
            'Error: permission denied by policy',
        ])
        evidence = runner.subagent_observer_evidence(conflict)
        self.assertEqual(evidence['successful_spawn_calls'], 0)
        self.assertEqual(evidence['failed_spawn_results'], {'permission,spawn_success': 1})
        self.assertTrue(conflict['tool_results'][0]['conflict'])

    def test_v1_spawn_wait_requires_same_agent_namespace_and_no_fork(self):
        def run_case(wait_target, fork_context=False, wait_namespace='multi_agent_v1', duplicate=None,
                     advertise_collaboration=False, replay_spawn_agent=None):
            observer = object.__new__(runner.ResponsesObserver)
            observer.lock = __import__('threading').Lock()
            observer.request_count = 0
            observer.tool_shapes = []
            observer.output_calls = []
            observer.tool_result_inputs = runner.Counter()
            observer.tool_results = {}
            observer.call_tools = {}
            observer.call_argument_values = {}
            observer.call_wait_targets = {}
            observer.spawn_agent_values = {}
            observer.request_result_hashes = {}
            observer.next_context_id = 1
            observer.statuses = runner.Counter()
            observer.allowed_tool_names = set()
            observer.top_level_tools = set()
            observer.namespace_members = {}
            observer.allowed_argument_keys = {}
            observer.argument_schemas = {}
            namespaces = ['multi_agent_v1'] + (['collaboration'] if advertise_collaboration else [])
            tools = [{'type': 'namespace', 'name': namespace, 'tools': [
                {'name': 'spawn_agent', 'parameters': {'type': 'object', 'required': ['message'],
                    'properties': {'message': {'type': 'string'},
                                   'fork_context': {'type': 'boolean'}}}},
                {'name': 'wait_agent', 'parameters': {'type': 'object', 'required': ['targets'],
                    'properties': {'targets': {'type': 'array', 'items': {'type': 'string'}}}}}
            ]} for namespace in namespaces]
            first = observer.observe_request(json.dumps({'tools': tools, 'input': []}).encode())
            spawn = {'type': 'response.output_item.done', 'item': {'type': 'function_call',
                'call_id': 'spawn', 'name': 'spawn_agent', 'namespace': 'multi_agent_v1',
                'arguments': json.dumps({'message': 'fixture', 'fork_context': fork_context})}}
            observer.observe_response_line(('data: ' + json.dumps(spawn) + '\n').encode(), first)
            agent_id = '11111111-1111-4111-8111-111111111111'
            spawn_output = {'type': 'function_call_output', 'call_id': 'spawn',
                            'output': json.dumps({'agent_id': agent_id, 'nickname': None})}
            if replay_spawn_agent is not None:
                observer.observe_request(json.dumps(
                    {'tools': tools, 'input': [spawn_output]}).encode())
                spawn_output = {'type': 'function_call_output', 'call_id': 'spawn',
                    'output': json.dumps({'agent_id': replay_spawn_agent, 'nickname': None})}
            second = observer.observe_request(json.dumps(
                {'tools': tools, 'input': [spawn_output]}).encode())
            wait = {'type': 'response.output_item.done', 'item': {'type': 'function_call',
                'call_id': 'wait', 'name': 'wait_agent', 'namespace': wait_namespace,
                'arguments': json.dumps({'targets': [wait_target]})}}
            observer.observe_response_line(('data: ' + json.dumps(wait) + '\n').encode(), second)
            if duplicate is not None:
                wait['item']['arguments'] = json.dumps({'targets': [duplicate]})
                observer.observe_response_line(('data: ' + json.dumps(wait) + '\n').encode(), second)
            wait_output = {'type': 'function_call_output', 'call_id': 'wait',
                'output': json.dumps({'status': {wait_target: {'completed': 'done'}},
                                      'timed_out': False})}
            observer.observe_request(json.dumps(
                {'tools': tools, 'input': [spawn_output, wait_output]}).encode())
            return observer.summary()

        agent = '11111111-1111-4111-8111-111111111111'
        passing = runner.subagent_observer_evidence(run_case(agent))
        self.assertEqual(passing['successful_spawn_calls'], 1)
        self.assertTrue(passing['normal_wait_result_observed'])
        self.assertFalse(runner.subagent_observer_evidence(
            run_case('22222222-2222-4222-8222-222222222222'))['normal_wait_result_observed'])
        self.assertFalse(runner.subagent_observer_evidence(
            run_case(agent, fork_context=True))['successful_spawn_calls'])
        self.assertFalse(runner.subagent_observer_evidence(
            run_case(agent, wait_namespace='collaboration', advertise_collaboration=True)
        )['normal_wait_result_observed'])
        self.assertFalse(runner.subagent_observer_evidence(
            run_case(agent, advertise_collaboration=True))['v1_schema_only'])
        duplicate = run_case(agent, duplicate='22222222-2222-4222-8222-222222222222')
        self.assertTrue(next(call for call in duplicate['output_calls']
                             if call['name'] == 'wait_agent')['metadata_conflict'])
        self.assertFalse(runner.subagent_observer_evidence(duplicate)['normal_wait_result_observed'])
        other = '22222222-2222-4222-8222-222222222222'
        identity_conflict = run_case(other, replay_spawn_agent=other)
        self.assertTrue(next(result for result in identity_conflict['tool_results']
                             if result['categories'] == ['spawn_success'])['conflict'])
        self.assertEqual(runner.subagent_observer_evidence(
            identity_conflict)['successful_spawn_calls'], 0)

    def test_v1_run_uses_boolean_feature_flag_without_nested_override(self):
        instance = object.__new__(runner.CodexRunner)
        instance.multi_agent_version = 'v1'
        instance.workspace = Path('.')
        instance.env = {}
        instance.base_command = lambda ephemeral=True: ['codex', '-c', 'features.multi_agent_v2=false']
        completed = runner.subprocess.CompletedProcess([], 0, '', '')
        with patch.object(runner, 'run_owned_process', return_value=(completed, False)) as invoked:
            instance.run('fixture', enable_agents=True)
        command = invoked.call_args.args[0]
        self.assertIn('features.multi_agent=true', command)
        self.assertIn('agents.enabled=true', command)
        self.assertNotIn('features.multi_agent_v2.enabled=false', command)

    def test_observer_reset_makes_subagent_schema_phase_local(self):
        observer = object.__new__(runner.ResponsesObserver)
        observer.lock = __import__('threading').Lock()
        observer.request_count = 2
        observer.tool_shapes = [[{'type': 'namespace', 'name': 'collaboration'}]]
        observer.output_calls = [{'name': 'spawn_agent'}]
        observer.tool_result_inputs = runner.Counter({'old': 1})
        observer.tool_results = {'old': {}}
        observer.call_tools = {'old': {}}
        observer.call_argument_values = {'old': 'private'}
        observer.call_wait_targets = {'old': {'private'}}
        observer.spawn_agent_values = {'old': 'private'}
        observer.request_result_hashes = {1: {'old'}}
        observer.next_context_id = 3
        observer.allowed_tool_names = {'spawn_agent'}
        observer.top_level_tools = {'exec_command'}
        observer.namespace_members = {'collaboration': {'spawn_agent'}}
        observer.allowed_argument_keys = {('collaboration', 'spawn_agent'): {'message'}}
        observer.argument_schemas = {('collaboration', 'spawn_agent'): {'type': 'object'}}
        observer.statuses = runner.Counter({'200': 2})
        snapshot = observer.summary()
        observer.reset_observations()
        self.assertEqual(observer.request_count, 0)
        self.assertEqual(observer.next_context_id, 1)
        self.assertEqual(observer.tool_shapes, [])
        self.assertEqual(observer.namespace_members, {})
        self.assertEqual(observer.spawn_agent_values, {})
        self.assertEqual(observer.statuses, {})
        self.assertEqual(snapshot['distinct_tool_shapes'],
                         [[{'type': 'namespace', 'name': 'collaboration'}]])
        observer.tool_shapes.append([{'type': 'namespace', 'name': 'multi_agent_v1'}])
        self.assertEqual(snapshot['distinct_tool_shapes'],
                         [[{'type': 'namespace', 'name': 'collaboration'}]])

    def test_duplicate_call_metadata_and_fake_output_type_cannot_correlate(self):
        observer = object.__new__(runner.ResponsesObserver)
        observer.lock = __import__('threading').Lock()
        observer.request_count = 0
        observer.tool_shapes = []
        observer.output_calls = []
        observer.tool_result_inputs = runner.Counter()
        observer.tool_results = {}
        observer.call_tools = {}
        observer.call_argument_values = {}
        observer.request_result_hashes = {}
        observer.next_context_id = 1
        observer.statuses = runner.Counter()
        observer.allowed_tool_names = set()
        observer.top_level_tools = set()
        observer.namespace_members = {}
        observer.allowed_argument_keys = {}
        observer.argument_schemas = {}
        tool = {'type': 'namespace', 'name': 'collaboration', 'tools': [{
            'name': 'spawn_agent', 'parameters': {'type': 'object',
                'required': ['task_name'], 'properties': {'task_name': {'type': 'string'}}}}]}
        context = observer.observe_request(json.dumps({'tools': [tool], 'input': []}).encode())
        for task_name in ('first_task', 'different_task'):
            event = {'type': 'response.output_item.done', 'item': {'type': 'function_call',
                'call_id': 'duplicate-call', 'name': 'spawn_agent', 'namespace': 'collaboration',
                'arguments': json.dumps({'task_name': task_name})}}
            observer.observe_response_line(('data: ' + json.dumps(event) + '\n').encode(), context)
        observer.observe_request(json.dumps({'tools': [tool], 'input': [{
            'type': 'evil_call_output', 'call_id': 'duplicate-call',
            'output': json.dumps({'task_name': '/root/first_task'})}]}).encode())
        summary = observer.summary()
        self.assertTrue(summary['output_calls'][0]['metadata_conflict'])
        self.assertEqual(summary['tool_results'], [])
        self.assertEqual(runner.subagent_observer_evidence(summary)['successful_spawn_calls'], 0)

    def test_tool_result_categories_are_fixed(self):
        self.assertEqual(runner.tool_result_category('Error: missing required field task_name'),
                         'invalid_arguments')
        self.assertEqual(runner.tool_result_category('permission denied by policy'), 'permission')
        self.assertEqual(runner.tool_result_category('maximum active agents reached'), 'agent_limit')
        self.assertEqual(runner.tool_result_category('fork_turns invalid: expected all or none'),
                         'invalid_fork_turns')
        self.assertEqual(runner.tool_result_category('task supervisor runtime unavailable'),
                         'task_context_unavailable')
        self.assertEqual(runner.tool_result_category('synthetic success body'), 'other')

    def test_json_schema_match_checks_enum_required_and_types(self):
        schema = {'type': 'object', 'additionalProperties': False,
                  'required': ['task_name', 'fork_turns'], 'properties': {
                      'task_name': {'type': 'string'},
                      'fork_turns': {'enum': ['none', 'all'], 'type': 'string'}}}
        self.assertTrue(runner.json_schema_matches(
            {'task_name': 'fixture', 'fork_turns': 'none'}, schema))
        self.assertFalse(runner.json_schema_matches(
            {'task_name': 'fixture', 'fork_turns': 'current'}, schema))
        self.assertFalse(runner.json_schema_matches({'task_name': 'fixture'}, schema))


if __name__ == '__main__':
    unittest.main()
