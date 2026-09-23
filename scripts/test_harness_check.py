"""Offline fixture regressions for the installed Harness acceptance runner."""
from collections import Counter
import copy
import importlib.util
from pathlib import Path
import sys
import tempfile
import time
from types import SimpleNamespace
import unittest


scripts_dir = Path(__file__).parent
sys.path.insert(0, str(scripts_dir))
spec = importlib.util.spec_from_file_location('harness_check', scripts_dir / 'harness-check.py')
runner = importlib.util.module_from_spec(spec)
spec.loader.exec_module(runner)

search_spec = importlib.util.spec_from_file_location(
    'harness_search_check', scripts_dir / 'harness-search-check.py')
search_runner = importlib.util.module_from_spec(search_spec)
search_spec.loader.exec_module(search_runner)


class FakeSettingsHarness:
    def __init__(self, provider_base='http://127.0.0.1:9999/v1', search=None):
        search = search or {'baseURL': 'http://127.0.0.1:9999/anthropic/v1',
                            'apiKeyEnv': 'OLD_TOKEN', 'model': 'deepseek-old', 'maxUses': 1}
        self.sections = {
            'llm-pi-ai': {'ns': 'llm-pi-ai', 'revision': 1,
                'user': {'providers': {'uart2llm': {'baseURL': provider_base}}},
                'value': {'providers': {'uart2llm': {'baseURL': provider_base}}}},
            'web-search-deepseek': {'ns': 'web-search-deepseek', 'revision': 1,
                'user': dict(search), 'value': dict(search)},
        }
        self.commit_then_raise = False
        self.mutations = 0

    def rpc(self, method, **args):
        if method == 'settings/describe':
            return {'namespaces': copy.deepcopy(list(self.sections.values()))}
        if method == 'session/list':
            return {'items': []}
        if method != 'settings/mutate':
            raise AssertionError(method)
        section = self.sections[args['ns']]
        self.assert_revision = args['expectedRevision']
        if self.assert_revision != section['revision']:
            raise RuntimeError('revision_conflict')
        for op in args['ops']:
            for target_name in ('user', 'value'):
                target = section[target_name]
                for part in op['path'][:-1]:
                    target = target.setdefault(part, {})
                if op['op'] == 'set':
                    target[op['path'][-1]] = op['value']
                else:
                    target.pop(op['path'][-1], None)
        section['revision'] += 1
        self.mutations += 1
        if self.commit_then_raise:
            self.commit_then_raise = False
            raise RuntimeError('response_lost_after_commit')
        return {}


def fake_child(marker=False, reason='completed'):
    return SimpleNamespace(
        markers={'SUBAGENT-AUDIT-DONE'} if marker else set(),
        counts=Counter({'request/header': 1, 'assistant/message': 1}),
        tools={'read': {'name': 'read', 'result_received': True, 'is_error': False}},
        turn_ends=[{'reason': reason}])


class FakeFollow(SimpleNamespace):
    def close(self):
        pass


class FixtureTests(unittest.TestCase):
    def test_fixture_is_its_own_project_with_discoverable_skill(self):
        with tempfile.TemporaryDirectory() as directory:
            workspace = Path(directory) / 'workspace'
            workspace.mkdir()
            runner.fixture(workspace)
            self.assertTrue((workspace / '.git').is_dir())
            skill = workspace / '.dsh/skills/money-review/SKILL.md'
            self.assertTrue(skill.is_file())
            text = skill.read_text(encoding='utf-8')
            self.assertIn('name: money-review', text)
            self.assertIn('MONEY-SKILL-LOADED', text)

    def test_smoke_marker_requires_entire_assistant_message(self):
        follow = runner.Follow(None, 'session')
        follow.event({'seq': 0, 'type': 'assistant/message', 'data': {'message': {'content': [
            {'type': 'text', 'text': 'I cannot comply. UART2LLM_HARNESS_SMOKE_OK'}]}}})
        self.assertIn('UART2LLM_HARNESS_SMOKE_OK', follow.markers)
        self.assertEqual(follow.exact_messages['UART2LLM_HARNESS_SMOKE_OK'], 0)
        follow.event({'seq': 1, 'type': 'assistant/message', 'data': {'message': {'content': [
            {'type': 'text', 'text': '  UART2LLM_HARNESS_SMOKE_OK\n'}]}}})
        self.assertEqual(follow.exact_messages['UART2LLM_HARNESS_SMOKE_OK'], 1)

    def test_workflow_child_evidence_rejects_parent_echo_and_aborted_child(self):
        parent_markers = {'SUBAGENT-AUDIT-DONE'}
        child = fake_child(marker=False, reason='aborted')
        self.assertIn('SUBAGENT-AUDIT-DONE', parent_markers)
        self.assertFalse(runner.child_audit_verified(child))
        self.assertFalse(runner.child_audit_verified(fake_child(marker=True, reason='aborted')))
        self.assertTrue(runner.child_audit_verified(fake_child(marker=True, reason='completed')))

    def test_routes_and_gateway_traffic_require_positive_evidence(self):
        empty = SimpleNamespace(events=[])
        self.assertFalse(runner.routes_match([empty], 'uart2llm', 'deepseek-flash'))
        routed = SimpleNamespace(events=[{'route': {
            'provider': 'uart2llm', 'model': 'deepseek-flash'}}])
        self.assertTrue(runner.routes_match([routed], 'uart2llm', 'deepseek-flash'))
        clean = {'requests': 1, 'completed': 1, 'succeeded': 1, 'failed': 0,
                 'outcome_unknown': 0, 'cancelled': 0, 'rejected': 0,
                 'stream_errors': 0, 'stream_incomplete': 0, 'terminal_unobserved': 0}
        self.assertFalse(runner.gateway_traffic_observed({'protocol_delta': {}}))
        self.assertTrue(runner.gateway_traffic_observed({'protocol_delta': {'chat': clean}}))
        self.assertFalse(runner.gateway_traffic_observed(
            {'protocol_delta': {'chat': clean}}, protocols=('chat', 'anthropic')))
        self.assertTrue(runner.gateway_traffic_observed(
            {'protocol_delta': {'chat': clean, 'anthropic': clean}}, protocols=('chat', 'anthropic')))
        failed = dict(clean, succeeded=0, failed=1)
        self.assertFalse(runner.gateway_traffic_observed({'protocol_delta': {'chat': failed}}))
        cancelled = dict(clean, succeeded=0, failed=1, cancelled=1)
        self.assertFalse(runner.gateway_traffic_observed({'protocol_delta': {'chat': cancelled}}))
        self.assertTrue(runner.gateway_traffic_observed(
            {'protocol_delta': {'chat': cancelled}}, allow_cancelled=True))

    def test_protocol_deltas_are_per_route_not_aggregate(self):
        before = {'protocols': {'chat': {'requests': 5, 'completed': 5, 'succeeded': 5},
                                'anthropic': {'requests': 2, 'completed': 2, 'succeeded': 2}}}
        after = {'protocols': {'chat': {'requests': 7, 'completed': 7, 'succeeded': 7},
                               'anthropic': {'requests': 3, 'completed': 3, 'succeeded': 3}}}
        delta = runner.protocol_deltas(before, after)
        self.assertEqual(delta['chat']['requests'], 2)
        self.assertEqual(delta['anthropic']['requests'], 1)

    def test_provider_route_restores_commit_when_mutate_response_is_lost(self):
        harness = FakeSettingsHarness()
        route = runner.ProviderRouteOverride(harness, 'uart2llm', 'http://127.0.0.1:8765')
        harness.commit_then_raise = True
        with self.assertRaisesRegex(RuntimeError, 'response_lost_after_commit'):
            route.apply()
        self.assertTrue(route.attempted)
        self.assertEqual(harness.sections['llm-pi-ai']['value']['providers']['uart2llm']['baseURL'],
                         'http://127.0.0.1:8765/v1')
        self.assertTrue(route.restore())
        self.assertEqual(harness.sections['llm-pi-ai']['user']['providers']['uart2llm']['baseURL'],
                         'http://127.0.0.1:9999/v1')

    def test_provider_route_rejects_non_loopback_before_rpc(self):
        harness = FakeSettingsHarness()
        route = runner.ProviderRouteOverride(harness, 'uart2llm', 'http://example.com:8765')
        with self.assertRaisesRegex(ValueError, 'loopback'):
            route.apply()
        self.assertEqual(harness.mutations, 0)

    def test_provider_route_does_not_restore_preexisting_target(self):
        harness = FakeSettingsHarness(provider_base='http://127.0.0.1:8765/v1')
        route = runner.ProviderRouteOverride(harness, 'uart2llm', 'http://127.0.0.1:8765')
        route.apply()
        self.assertTrue(route.preexisting_target)
        self.assertFalse(route.attempted)
        self.assertTrue(route.restore())
        self.assertEqual(harness.mutations, 0)

    def test_provider_route_restore_refuses_external_conflict(self):
        harness = FakeSettingsHarness()
        route = runner.ProviderRouteOverride(harness, 'uart2llm', 'http://127.0.0.1:8765')
        route.apply()
        section = harness.sections['llm-pi-ai']
        section['value']['providers']['uart2llm']['baseURL'] = 'http://127.0.0.1:7777/v1'
        section['user']['providers']['uart2llm']['baseURL'] = 'http://127.0.0.1:7777/v1'
        section['revision'] += 1
        mutations = harness.mutations
        self.assertFalse(route.restore())
        self.assertEqual(harness.mutations, mutations)

    def test_search_route_restores_commit_when_mutate_response_is_lost(self):
        harness = FakeSettingsHarness()
        namespace = harness.rpc('settings/describe')['namespaces'][1]
        target = {'baseURL': 'http://127.0.0.1:8765/anthropic/v1',
                  'apiKeyEnv': 'TOKEN', 'model': 'deepseek-flash', 'maxUses': 2}
        route = search_runner.SearchRouteOverride(harness, namespace, target)
        harness.commit_then_raise = True
        with self.assertRaisesRegex(RuntimeError, 'response_lost_after_commit'):
            route.apply()
        self.assertTrue(route.attempted)
        self.assertTrue(route.restore())
        self.assertEqual(harness.sections['web-search-deepseek']['user']['baseURL'],
                         'http://127.0.0.1:9999/anthropic/v1')

    def test_search_route_does_not_restore_preexisting_target(self):
        target = {'baseURL': 'http://127.0.0.1:8765/anthropic/v1',
                  'apiKeyEnv': 'TOKEN', 'model': 'deepseek-flash', 'maxUses': 2}
        harness = FakeSettingsHarness(search=target)
        namespace = harness.rpc('settings/describe')['namespaces'][1]
        route = search_runner.SearchRouteOverride(harness, namespace, target)
        route.apply()
        self.assertTrue(route.preexisting_target)
        self.assertFalse(route.attempted)
        self.assertTrue(route.restore())
        self.assertEqual(harness.mutations, 0)

    def test_search_prompt_requires_verbatim_result_without_injecting_a_url(self):
        self.assertIn('SOURCE_URL: <exact URL>', search_runner.SEARCH_PROMPT)
        self.assertNotIn('http://', search_runner.SEARCH_PROMPT)
        self.assertNotIn('https://', search_runner.SEARCH_PROMPT)

    def test_search_citation_requires_an_exact_returned_url(self):
        returned = {'https://docs.example.test/chip?rev=3'}
        self.assertEqual(
            search_runner.cited_returned_urls(returned, [
                'SOURCE_URL: https://docs.example.test/chip?rev=3']),
            returned)
        self.assertFalse(search_runner.cited_returned_urls(returned, [
            'SOURCE_URL: https://docs.example.test/chip']))
        self.assertFalse(search_runner.cited_returned_urls(returned, [
            'Source: official chip documentation']))

    def test_cleanup_fails_when_owned_worker_has_no_terminal_evidence(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            ready = root / 'worker.ready'
            ready.write_text('ready', encoding='ascii')
            follow = FakeFollow(tools={'pwsh': {'name': 'pwsh', 'background': True}}, owned_jobs={'job-1'})
            harness_runner = runner.Runner(SimpleNamespace(), root, time.monotonic() + 1)
            harness_runner.worker_cleanup_timeout = 0.01
            harness_runner.follows.append(follow)
            harness_runner.worker_guards.append({'stop': root/'worker.stop', 'ready': ready,
                'exited': root/'worker.exited', 'follow': follow})
            errors = harness_runner.cleanup()
            self.assertTrue(any('fixture_worker_exit' in error for error in errors))

    def test_cleanup_accepts_owned_job_terminal_proof_without_sentinel(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            ready = root / 'worker.ready'
            ready.write_text('ready', encoding='ascii')
            follow = FakeFollow(tools={'output': {'name': 'job_output', 'targets_own_job': True,
                'job_status_killed': True}}, owned_jobs={'job-1'})
            harness_runner = runner.Runner(SimpleNamespace(), root, time.monotonic() + 1)
            harness_runner.follows.append(follow)
            harness_runner.worker_guards.append({'stop': root/'worker.stop', 'ready': ready,
                'exited': root/'worker.exited', 'follow': follow})
            self.assertEqual(harness_runner.cleanup(), [])


if __name__ == '__main__':
    unittest.main()
