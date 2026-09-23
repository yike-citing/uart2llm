#!/usr/bin/env python3
"""Positive acceptance for Harness native DeepSeek search through Anthropic HTTP/SSE.

Temporarily point only the search namespace at the local endpoint and restore
the exact changed user fields. The first-party provider must return structured
sources; model prose and a transport-only 2xx are not acceptance evidence.
"""
import argparse
from datetime import datetime, timezone
import importlib.util
import json
from pathlib import Path
import re
import time
import uuid
from harness_support import Harness

spec = importlib.util.spec_from_file_location('harness_check', Path(__file__).with_name('harness-check.py'))
hc = importlib.util.module_from_spec(spec)
spec.loader.exec_module(hc)


SEARCH_PROMPT = (
    'Test the installed web_search tool exactly once: search for ESP32-S3 official technical '
    'documentation. Do not answer from memory and do not use web_fetch, shell, another provider '
    'or a fallback. After the tool returns structured sources, copy one returned URL verbatim '
    'onto its own line as SOURCE_URL: <exact URL>, then finish with HARNESS-NATIVE-SEARCH-OK. '
    'A title, footnote number, or rewritten URL is not sufficient. If it fails, report that '
    'failure briefly. Do not change endpoint settings or ask me a question; this is a controlled test.'
)


def cited_returned_urls(source_urls, assistant_text):
    return {url for url in source_urls if any(url in text for text in assistant_text)}


class SearchRouteOverride:
    """Temporarily replace only the search route fields under revision guards."""
    def __init__(self, harness, namespace, route):
        self.harness, self.ns, self.route = harness, namespace['ns'], route
        self.before = dict(namespace.get('user', {}))
        self.initial = namespace
        self.attempted = False
        self.preexisting_target = False
        self.verified = False

    def describe(self):
        return next(n for n in self.harness.rpc('settings/describe')['namespaces']
                    if n['ns'] == self.ns)

    def matches_target(self, namespace):
        return all(namespace.get('value', {}).get(key) == value for key, value in self.route.items())

    def apply(self):
        if self.matches_target(self.initial):
            self.preexisting_target = True
            self.verified = True
            return
        self.attempted = True
        self.harness.rpc('settings/mutate', ns=self.ns, expectedRevision=self.initial['revision'],
            ops=[{'op': 'set', 'path': [key], 'value': value} for key, value in self.route.items()])
        self.verified = self.matches_target(self.describe())
        if not self.verified:
            raise RuntimeError('search route mutation was not observed')

    def restore(self):
        if not self.attempted:
            return True
        current = self.describe()
        if not self.matches_target(current):
            return False
        restore_ops = [
            {'op': 'set', 'path': [key], 'value': self.before[key]} if key in self.before
            else {'op': 'unset', 'path': [key]} for key in self.route]
        mutation_error = None
        try:
            self.harness.rpc('settings/mutate', ns=self.ns,
                             expectedRevision=current['revision'], ops=restore_ops)
        except Exception as error:
            mutation_error = error
        actual = self.describe().get('user', {})
        matched = all((key in actual) == (key in self.before)
                      and actual.get(key) == self.before.get(key) for key in self.route)
        if mutation_error and not matched:
            raise mutation_error
        return matched


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--report', required=True, type=Path)
    parser.add_argument('--harness-base', default='http://127.0.0.1:3080')
    parser.add_argument('--cookie-file', type=Path)
    parser.add_argument('--gateway-base', default='http://127.0.0.1:8765')
    parser.add_argument('--admin-base', default='http://127.0.0.1:8766')
    parser.add_argument('--runtime', type=Path)
    parser.add_argument('--data-dir', type=Path)
    parser.add_argument('--provider', default='uart2llm')
    parser.add_argument('--model', choices=['deepseek-flash', 'deepseek-v4-pro'], default='deepseek-flash')
    args = parser.parse_args()
    if args.report.exists(): parser.error('Preserve existing report; choose a new path')
    if not re.fullmatch(r'deepseek-[a-z0-9.-]+', args.model):
        parser.error('invalid model id')
    if not re.fullmatch(r'http://(?:127\.0\.0\.1|localhost):\d+', args.gateway_base.rstrip('/')):
        parser.error('--gateway-base must be loopback HTTP with an explicit port')
    hc.PROVIDER, hc.MODEL = args.provider, args.model
    h = Harness(args.harness_base, args.cookie_file)
    w = hc.ROOT / '.local/harness-acceptance' / ('search-' + uuid.uuid4().hex[:8])
    w.mkdir(parents=True)
    (w/'AGENTS.md').write_text('Synthetic search transport probe. Do not read files, write files, run commands, '
        'change settings or use web_fetch. Only the single requested web_search call is allowed.\n', encoding='utf-8')
    report = {'client': 'installed DeepSeek Harness Web', 'phase': 'search', 'passed': False,
        'full_feature_acceptance': False, 'started_utc': datetime.now(timezone.utc).isoformat(),
        'search_base': args.gateway_base.rstrip('/')+'/anthropic/v1',
        'search_model': args.model, 'provider': args.provider, 'checks': {}}
    runner = None
    monitor = None
    provider_route = hc.ProviderRouteOverride(h, args.provider, args.gateway_base)
    search_override = None
    search_route = None
    try:
        provider_route.apply()
        namespaces = {n['ns']: n for n in h.rpc('settings/describe')['namespaces']}
        search_namespace = namespaces['web-search-deepseek']
        if any(s['set'] for s in search_namespace.get('secrets', [])):
            raise RuntimeError('literal search credential exists; preserve it and stop this probe')
        if any(s['running'] for s in h.rpc('session/list', _request={})['items']):
            raise RuntimeError('wait for existing Harness tasks before temporary search configuration')
        provider = namespaces['llm-pi-ai']['value']['providers'].get(args.provider, {})
        ref = provider.get('apiKeyEnv')
        if provider.get('baseURL') != args.gateway_base.rstrip('/')+'/v1' or not ref:
            raise RuntimeError('expected the selected local provider and credential reference')
        search_route = {'baseURL': report['search_base'], 'apiKeyEnv': ref,
                        'model': args.model, 'maxUses': 2}
        search_override = SearchRouteOverride(h, search_namespace, search_route)
        search_override.apply()
        report['checks']['search_route_verified'] = search_override.verified
        monitor = hc.ProxyMonitor(args.admin_base, args.runtime, args.data_dir)
        runner = hc.Runner(h, w, time.monotonic()+120)
        f = runner.create()
        reason = runner.prompt(f, SEARCH_PROMPT)
        page = h.rpc('session/page', request={'address': f.address, 'throughSeq': f.cursor, 'maxMessages': 100})
        source_results = []
        source_urls = set()
        assistant_text = []
        for record in page['records']:
            e = record.get('event', {})
            text = '\n'.join(hc.text_blocks(e.get('data', {}).get('message', {}).get('content')))
            if e.get('type') == 'assistant/message':
                assistant_text.append(text)
            if e.get('type') != 'tool/result':
                continue
            urls = set(re.findall(r'https?://[^\s<>)\]]+', text))
            source_urls.update(urls)
            source_results.append({'bytes': len(text.encode()), 'sha256': hc.sha(text.encode()),
                'has_sources_section': 'Sources:' in text, 'source_url_count': len(urls)})
        search = [t for t in f.tools.values() if t.get('name') == 'web_search']
        cited_urls = cited_returned_urls(source_urls, assistant_text)
        report['checks'].update({'model_turn_completed': reason == 'completed',
            'native_search_tool_called': len(search) == 1,
            'native_search_tool_succeeded': len(search) == 1 and not search[0].get('is_error'),
            'structured_sources_observed': len(source_results) == 1
                and source_results[0]['has_sources_section']
                and source_results[0]['source_url_count'] > 0,
            'model_cited_returned_source': bool(cited_urls),
            'completion_marker_received': 'HARNESS-NATIVE-SEARCH-OK' in f.markers,
            'no_fetch_or_shell_fallback': all(t.get('name') == 'web_search' for t in f.tools.values())})
        report['search_results'] = source_results
        report['cited_source_count'] = len(cited_urls)
    except Exception as error: report['error'] = hc.safe_error(error)
    finally:
        if monitor:
            try:
                report['proxy'] = monitor.finish()
                report['checks']['proxy_capacity_held'] = report['proxy']['peak_active'] <= 4
                report['checks']['management_responsive'] = not report['proxy']['errors']
                report['checks']['proxy_idle_after_run'] = report['proxy']['after']['active'] == 0
                report['checks']['gateway_requests_observed'] = hc.gateway_traffic_observed(
                    report['proxy'], protocols=('chat', 'anthropic'))
                report['checks']['no_proxy_failures'] = report['proxy']['delta']['failed'] == 0
            except Exception as error:
                report['monitor_error'] = hc.safe_error(error)
        if runner:
            report['cleanup_errors'] = runner.cleanup()
            report['sessions'] = [follow.summary() for follow in runner.follows]
            report['checks']['all_model_routes_local'] = hc.routes_match(
                runner.follows, args.provider, args.model)
            report['checks']['cleanup_completed'] = not report['cleanup_errors']
        if search_override:
            try:
                report['checks']['configuration_restored'] = search_override.restore()
                if not report['checks']['configuration_restored']:
                    report['restore_conflict'] = True
            except Exception as error:
                report['checks']['configuration_restored'] = False
                report['restore_error'] = hc.safe_error(error)
        try:
            report['checks']['provider_route_verified'] = provider_route.verified
            report['checks']['provider_route_restored'] = provider_route.restore()
        except Exception as error:
            report['checks']['provider_route_restored'] = False
            report['provider_restore_error'] = hc.safe_error(error)
        report['finished_utc'] = datetime.now(timezone.utc).isoformat()
        report['passed'] = bool(report['checks']) and all(report['checks'].values()) \
            and 'error' not in report and 'restore_error' not in report \
            and 'provider_restore_error' not in report and 'monitor_error' not in report
        args.report.parent.mkdir(parents=True, exist_ok=True)
        args.report.write_text(json.dumps(report, ensure_ascii=False, indent=2)+'\n', encoding='utf-8')
        print(json.dumps({key:value for key,value in report.items() if key != 'sessions'}, ensure_ascii=True))
    return 0 if report['passed'] else 1


if __name__ == '__main__': raise SystemExit(main())
