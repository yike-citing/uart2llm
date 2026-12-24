package gateway

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"uart2llm/internal/link"
)

type sessionEpochDialer interface {
	SessionEpoch() uint64
}

type poolKey struct {
	scheme         string
	host           string
	connectTimeout int
	headerTimeout  int
	idleTimeout    int
	queueTimeout   int
	tlsConfig      *tls.Config
}

type upstreamPool struct {
	mu    sync.Mutex
	epoch uint64
	items map[poolKey]*http.Transport
	conns map[*pooledConn]struct{}
}

type pooledConn struct {
	net.Conn
	pool *upstreamPool
	once sync.Once
	err  error
}

func (c *pooledConn) Close() error {
	c.once.Do(func() {
		c.err = c.Conn.Close()
		if c.pool != nil {
			c.pool.mu.Lock()
			delete(c.pool.conns, c)
			c.pool.mu.Unlock()
		}
	})
	return c.err
}

func (p *upstreamPool) currentEpoch(d Dialer) uint64 {
	if ed, ok := d.(sessionEpochDialer); ok {
		return ed.SessionEpoch()
	}
	return 0
}

func (p *upstreamPool) transport(d Dialer, key poolKey) *http.Transport {
	queueTimeout := key.queueTimeout
	var staleTrs []*http.Transport
	var staleConns []*pooledConn
	defer func() {
		closeDetached(staleTrs, staleConns)
	}()

	epoch := p.currentEpoch(d)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.items == nil {
		p.items = make(map[poolKey]*http.Transport)
		p.conns = make(map[*pooledConn]struct{})
		p.epoch = epoch
	} else if p.epoch != epoch {
		staleTrs, staleConns = p.detachLocked()
		p.epoch = epoch
	}
	if tr, ok := p.items[key]; ok {
		return tr
	}
	connectTimeout := time.Duration(key.connectTimeout) * time.Second
	if connectTimeout <= 0 {
		connectTimeout = 30 * time.Second
	}
	headerTimeout := time.Duration(key.headerTimeout) * time.Second
	if headerTimeout <= 0 {
		headerTimeout = 120 * time.Second
	}
	idleTimeout := time.Duration(key.idleTimeout) * time.Second
	if idleTimeout <= 0 {
		idleTimeout = 120 * time.Second
	}
	var tr *http.Transport
	tr = &http.Transport{
		Proxy:                 nil,
		DisableKeepAlives:     false,
		DisableCompression:    false,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   8,
		MaxConnsPerHost:       8,
		IdleConnTimeout:       45 * time.Second,
		ResponseHeaderTimeout: headerTimeout,
		TLSHandshakeTimeout:   connectTimeout,
		TLSClientConfig:       key.tlsConfig,
		HTTP2: &http.HTTP2Config{
			SendPingTimeout: 15 * time.Second,
			PingTimeout:     5 * time.Second,
		},
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialWait := connectTimeout
			if queueTimeout > 0 && time.Duration(queueTimeout)*time.Second < dialWait {
				dialWait = time.Duration(queueTimeout) * time.Second
			}
			deadline := time.Now().Add(dialWait)
			for {
				if d == nil {
					return nil, errDialerNotConfigured
				}
				dialCtx, cancel := context.WithTimeout(ctx, connectTimeout)
				c, err := d.DialContext(dialCtx, network, address)
				cancel()
				if err == nil {
					pc := &pooledConn{Conn: &idleConn{Conn: c, idle: idleTimeout}, pool: p}
					p.mu.Lock()
					if p.items == nil || p.items[key] != tr {
						p.mu.Unlock()
						_ = c.Close()
						return nil, net.ErrClosed
					}
					if p.conns == nil {
						p.conns = make(map[*pooledConn]struct{})
					}
					p.conns[pc] = struct{}{}
					p.mu.Unlock()
					return pc, nil
				}
				if !errors.Is(err, link.ErrCapacity) || queueTimeout <= 0 || time.Now().After(deadline) {
					return nil, err
				}
				timer := time.NewTimer(120 * time.Millisecond)
				select {
				case <-ctx.Done():
					timer.Stop()
					return nil, ctx.Err()
				case <-timer.C:
				}
			}
		},
	}
	p.items[key] = tr
	return tr
}

func (p *upstreamPool) closeAll() {
	p.mu.Lock()
	trs, conns := p.detachLocked()
	p.mu.Unlock()
	closeDetached(trs, conns)
}

func (p *upstreamPool) detachLocked() ([]*http.Transport, []*pooledConn) {
	trs := make([]*http.Transport, 0, len(p.items))
	for _, tr := range p.items {
		trs = append(trs, tr)
	}
	conns := make([]*pooledConn, 0, len(p.conns))
	for c := range p.conns {
		conns = append(conns, c)
	}
	p.items = make(map[poolKey]*http.Transport)
	p.conns = make(map[*pooledConn]struct{})
	return trs, conns
}

func closeDetached(trs []*http.Transport, conns []*pooledConn) {
	for _, tr := range trs {
		tr.CloseIdleConnections()
	}
	for _, c := range conns {
		_ = c.Close()
	}
}
