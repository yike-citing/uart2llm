import { afterEach, describe, expect, it, vi } from 'vitest';

afterEach(() => {
  vi.unstubAllGlobals();
  vi.resetModules();
});

describe('api bootstrap and streamRequest', () => {
  it('extracts #boot=<ticket>, clears URL hash, and retries streamRequest on 401', async () => {
    const replaceState = vi.fn();
    vi.stubGlobal('window', {
      location: { hash: '#boot=tick-abc123', pathname: '/', search: '?x=1' },
      history: { replaceState },
    });

    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response('unauthorized', { status: 401 }))
      .mockResolvedValueOnce(new Response(JSON.stringify({ authenticated: true }), { status: 200 }))
      .mockResolvedValueOnce(new Response('data: ok\n\n', { status: 200 }));
    vi.stubGlobal('fetch', fetchMock);

    const mod = await import('./api');
    expect(replaceState).toHaveBeenCalledWith(null, '', '/?x=1');

    const res = await mod.streamRequest('/playground/chat', { model: 'm' });
    expect(res.status).toBe(200);
    expect(fetchMock).toHaveBeenCalledTimes(3);
    expect(fetchMock.mock.calls[1][0]).toBe('/admin/v1/session');
    const sessionBody = JSON.parse(String((fetchMock.mock.calls[1][1] as RequestInit).body));
    expect(sessionBody).toEqual({ ticket: 'tick-abc123' });
  });

  it('posts { token } in loginWithToken', async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(
      new Response(JSON.stringify({ authenticated: true }), { status: 200 }),
    );
    vi.stubGlobal('fetch', fetchMock);

    const mod = await import('./api');
    await mod.loginWithToken('  secret-admin-tok  ');
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock.mock.calls[0][0]).toBe('/admin/v1/session');
    const body = JSON.parse(String((fetchMock.mock.calls[0][1] as RequestInit).body));
    expect(body).toEqual({ token: 'secret-admin-tok' });
  });

  it('notifies onAuthRequired listeners when session refresh fails with 401', async () => {
    vi.stubGlobal('window', {
      location: { hash: '#boot=stale-ticket', pathname: '/', search: '' },
      history: { replaceState: vi.fn() },
    });
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response('unauthorized', { status: 401 }))
      .mockResolvedValueOnce(new Response('{"error":{"code":"bootstrap_required","message":"bootstrap_required"}}', { status: 401 }));
    vi.stubGlobal('fetch', fetchMock);

    const mod = await import('./api');
    const listener = vi.fn();
    const unsub = mod.onAuthRequired(listener);
    await expect(mod.request('/state')).rejects.toMatchObject({ status: 401 });
    expect(listener).toHaveBeenCalledTimes(1);
    unsub();
  });
});
