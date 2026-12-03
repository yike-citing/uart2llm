package gateway

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"uart2llm/internal/config"
)

func discoveryGateway(t *testing.T, handler http.Handler) (*Gateway, *httptest.Server, *config.Host) {
	t.Helper()
	up := httptest.NewTLSServer(handler)
	roots := x509.NewCertPool()
	roots.AddCert(up.Certificate())
	cfg := config.Default()
	cfg.UpstreamURL = up.URL
	cfg.MaxConcurrent = 4
	cfg.QueueTimeout = 0
	cfg.PoolEnabled = false
	g := &Gateway{
		Config: func() config.Host { return cfg }, Dialer: &testDial{}, Token: "local-secret",
		Key:       func() (string, error) { return "upstream-secret", nil },
		TLSConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
	}
	t.Cleanup(up.Close)
	return g, up, &cfg
}

func TestDiscoveryRoutesPreservePrefixesAndToggleOnlyTrailingV1(t *testing.T) {
	for _, tc := range []struct {
		base                                     string
		chat, chatAlternate, resp, respAlternate string
	}{
		{"https://example.test", "/v1/chat/completions", "/chat/completions", "/responses", "/v1/responses"},
		{"https://example.test/v1", "/v1/chat/completions", "/chat/completions", "/v1/responses", "/responses"},
		{"https://example.test/proxy", "/proxy/chat/completions", "/proxy/v1/chat/completions", "/proxy/responses", "/proxy/v1/responses"},
		{"https://example.test/proxy/v1", "/proxy/v1/chat/completions", "/proxy/chat/completions", "/proxy/v1/responses", "/proxy/responses"},
	} {
		t.Run(tc.base, func(t *testing.T) {
			cfg := config.Default()
			cfg.UpstreamURL = tc.base
			chat, responses, err := discoveryRoutes(cfg)
			if err != nil {
				t.Fatal(err)
			}
			if chat.ConfiguredPath != tc.chat || chat.AlternatePath != tc.chatAlternate || responses.ConfiguredPath != tc.resp || responses.AlternatePath != tc.respAlternate {
				t.Fatalf("route mismatch: chat=%+v responses=%+v", chat, responses)
			}
		})
	}
}

func TestDiscoveryProbesBothFamiliesAndSelectsOnlyDecisiveAlternate(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	g, _, _ := discoveryGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodOptions || r.Header.Get("Authorization") != "Bearer upstream-secret" {
			t.Errorf("unsafe discovery request: %s auth=%q", r.Method, r.Header.Get("Authorization"))
		}
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/chat/completions", "/responses":
			w.Header().Set("Allow", "POST")
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"error":{"code":"unsupported_endpoint","message":"route not found"}}`)
		}
	}))
	state := g.RefreshOpenAIDiscovery(context.Background())
	if state.Chat.ConfiguredPath != "/v1/chat/completions" || state.Chat.AlternatePath != "/chat/completions" || state.Chat.Selected != "alternate" || !state.Chat.Advertised {
		t.Fatalf("chat discovery mismatch: %+v", state.Chat)
	}
	if state.Responses.ConfiguredPath != "/responses" || state.Responses.AlternatePath != "/v1/responses" || state.Responses.Selected != "configured" || !state.Responses.Advertised {
		t.Fatalf("responses discovery mismatch: %+v", state.Responses)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 4 {
		t.Fatalf("expected four bounded probes, got %v", paths)
	}
	if stats := g.Statistics(); stats.Requests != 0 || g.Requests.Load() != 0 || g.Failures.Load() != 0 {
		t.Fatalf("discovery polluted LLM metrics: %+v", stats)
	}
	state.Chat.Candidates[0].Path = "/tampered"
	*state.CheckedAt = time.Time{}
	again := g.OpenAIDiscovery()
	if again.Chat.Candidates[0].Path == "/tampered" || again.CheckedAt == nil || again.CheckedAt.IsZero() {
		t.Fatalf("public discovery snapshot aliases internal state: %+v", again)
	}
}

func TestDiscoveryDoesNotTreatAuthenticationOrGeneric404AsUnsupported(t *testing.T) {
	for _, tc := range []struct {
		name, contentType, body string
		status                  int
		want                    string
	}{
		{"auth", "application/json", `{"error":"bad key"}`, http.StatusUnauthorized, "auth"},
		{"auth-message-inside-404", "application/json", `{"error":{"message":"unknown API key for this endpoint"}}`, http.StatusNotFound, "unknown"},
		{"generic-html", "text/html", `<h1>Not Found</h1>`, http.StatusNotFound, "unknown"},
		{"method-rejected", "application/json", `{"error":"method"}`, http.StatusMethodNotAllowed, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, _, _ := discoveryGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			state := g.RefreshOpenAIDiscovery(context.Background())
			if state.Chat.Status != tc.want || state.Responses.Status != tc.want {
				t.Fatalf("classification mismatch: %+v", state)
			}
		})
	}
}

type failingDiscoveryDialer struct{}

func (failingDiscoveryDialer) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, errors.New("offline")
}

type countingDiscoveryDialer struct {
	net.Dialer
	active     atomic.Int32
	max        atomic.Int32
	closeDelay time.Duration
}

func (d *countingDiscoveryDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := d.Dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	active := d.active.Add(1)
	for maximum := d.max.Load(); active > maximum && !d.max.CompareAndSwap(maximum, active); maximum = d.max.Load() {
	}
	return &countedDiscoveryConn{Conn: conn, owner: d}, nil
}

type countedDiscoveryConn struct {
	net.Conn
	owner *countingDiscoveryDialer
	once  sync.Once
}

func (c *countedDiscoveryConn) Close() error {
	var err error
	c.once.Do(func() {
		if c.owner.closeDelay > 0 {
			time.Sleep(c.owner.closeDelay)
		}
		err = c.Conn.Close()
		c.owner.active.Add(-1)
	})
	return err
}

func TestDiscoveryNetworkFailureIsDistinct(t *testing.T) {
	cfg := config.Default()
	g := &Gateway{Config: func() config.Host { return cfg }, Dialer: failingDiscoveryDialer{}, Key: func() (string, error) { return "key", nil }}
	state := g.RefreshOpenAIDiscovery(context.Background())
	if state.Status != "network" || state.Chat.Status != "network" || state.Responses.Status != "network" {
		t.Fatalf("network failure misclassified: %+v", state)
	}
}

func TestDiscoveryUsesSharedAdmissionWithoutMetrics(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	stop := func() { releaseOnce.Do(func() { close(release) }) }
	defer stop()
	g, _, cfg := discoveryGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusNoContent)
	}))
	cfg.MaxConcurrent = 1
	done := make(chan DiscoverySnapshot, 1)
	go func() { done <- g.RefreshOpenAIDiscovery(context.Background()) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("probe did not start")
	}
	if g.Active() != 1 || g.Statistics().Requests != 0 {
		t.Fatalf("probe bypassed shared admission or metrics isolation: active=%d stats=%+v", g.Active(), g.Statistics())
	}
	stop()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("probe did not finish")
	}
}

func TestAutomaticDiscoveryYieldsCapacityToFourRealClients(t *testing.T) {
	probeStarted := make(chan struct{}, 1)
	clientsStarted := make(chan struct{}, 4)
	releaseClients := make(chan struct{})
	g, _, cfg := discoveryGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			probeStarted <- struct{}{}
			<-r.Context().Done()
			return
		}
		clientsStarted <- struct{}{}
		<-releaseClients
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"resp","object":"response","status":"completed","usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
	}))
	counter := &countingDiscoveryDialer{closeDelay: 600 * time.Millisecond}
	g.Dialer = counter
	cfg.MaxConcurrent = 4
	id := discoveryIdentity(*cfg, "upstream-secret", 0)
	chat, responses, err := discoveryRoutes(*cfg)
	if err != nil {
		t.Fatal(err)
	}
	g.discovery.mu.Lock()
	g.discovery.identity = id
	g.discovery.state = DiscoverySnapshot{Status: "idle", Chat: chat, Responses: responses}
	g.discovery.expires = time.Now().Add(discoveryTTL)
	g.discovery.alternate = map[Protocol]bool{}
	g.discovery.mu.Unlock()
	go g.runAutomaticDiscovery(id)
	select {
	case <-probeStarted:
	case <-time.After(time.Second):
		t.Fatal("automatic probe did not start")
	}

	proxy := httptest.NewServer(g)
	defer proxy.Close()
	results := make(chan error, 4)
	startClients := make(chan struct{})
	for i := 0; i < 4; i++ {
		go func() {
			<-startClients
			res, err := http.DefaultClient.Do(request(http.MethodPost, proxy.URL+"/v1/responses", strings.NewReader(`{"model":"test"}`)))
			if err == nil {
				io.Copy(io.Discard, res.Body)
				res.Body.Close()
				if res.StatusCode != http.StatusOK {
					err = errors.New(res.Status)
				}
			}
			results <- err
		}()
	}
	close(startClients)
	for i := 0; i < 4; i++ {
		select {
		case <-clientsStarted:
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d real clients acquired capacity", i)
		}
	}
	if active := g.Active(); active != 4 {
		t.Fatalf("real clients did not occupy exactly four shared slots: %d", active)
	}
	close(releaseClients)
	for i := 0; i < 4; i++ {
		if err := <-results; err != nil {
			t.Fatalf("real client failed while preempting discovery: %v", err)
		}
	}
	if maximum := counter.max.Load(); maximum > 4 {
		t.Fatalf("discovery exceeded four upstream connections: %d", maximum)
	}
	if done := g.preemptAutomaticDiscovery(); done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("automatic discovery cleanup did not finish")
		}
	}
}

func TestAutomaticDiscoveryAllowsOnlyOneBoundedPreemptionWaiter(t *testing.T) {
	probeStarted := make(chan struct{}, 1)
	g, _, cfg := discoveryGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			probeStarted <- struct{}{}
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"resp","object":"response","status":"completed","usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
	}))
	counter := &countingDiscoveryDialer{closeDelay: 400 * time.Millisecond}
	g.Dialer = counter
	cfg.MaxConcurrent = 1
	id := discoveryIdentity(*cfg, "upstream-secret", 0)
	chat, responses, err := discoveryRoutes(*cfg)
	if err != nil {
		t.Fatal(err)
	}
	g.discovery.mu.Lock()
	g.discovery.identity = id
	g.discovery.state = DiscoverySnapshot{Status: "idle", Chat: chat, Responses: responses}
	g.discovery.expires = time.Now().Add(discoveryTTL)
	g.discovery.alternate = map[Protocol]bool{}
	g.discovery.mu.Unlock()
	go g.runAutomaticDiscovery(id)
	select {
	case <-probeStarted:
	case <-time.After(time.Second):
		t.Fatal("automatic probe did not start")
	}

	proxy := httptest.NewServer(g)
	defer proxy.Close()
	const clients = 6
	statuses := make(chan int, clients)
	start := make(chan struct{})
	for i := 0; i < clients; i++ {
		go func() {
			<-start
			res, requestErr := http.DefaultClient.Do(request(http.MethodPost, proxy.URL+"/v1/responses", strings.NewReader(`{"model":"test"}`)))
			if requestErr != nil {
				statuses <- 0
				return
			}
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
			statuses <- res.StatusCode
		}()
	}
	close(start)
	ok, rejected := 0, 0
	for i := 0; i < clients; i++ {
		select {
		case status := <-statuses:
			switch status {
			case http.StatusOK:
				ok++
			case http.StatusServiceUnavailable:
				rejected++
			default:
				t.Fatalf("unexpected client result: %d", status)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("preemption waiter did not finish within its bound")
		}
	}
	if ok != 1 || rejected != clients-1 {
		t.Fatalf("automatic cleanup admitted an unbounded waiter queue: ok=%d rejected=%d", ok, rejected)
	}
	if maximum := counter.max.Load(); maximum > 1 {
		t.Fatalf("discovery exceeded one configured upstream connection: %d", maximum)
	}
}

func TestAutomaticDiscoveryPreemptionWaitHonorsClientCancellation(t *testing.T) {
	probeStarted := make(chan struct{}, 1)
	g, _, cfg := discoveryGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			probeStarted <- struct{}{}
			<-r.Context().Done()
		}
	}))
	g.Dialer = &countingDiscoveryDialer{closeDelay: 600 * time.Millisecond}
	cfg.MaxConcurrent = 1
	id := discoveryIdentity(*cfg, "upstream-secret", 0)
	chat, responses, err := discoveryRoutes(*cfg)
	if err != nil {
		t.Fatal(err)
	}
	g.discovery.mu.Lock()
	g.discovery.identity = id
	g.discovery.state = DiscoverySnapshot{Status: "idle", Chat: chat, Responses: responses}
	g.discovery.expires = time.Now().Add(discoveryTTL)
	g.discovery.alternate = map[Protocol]bool{}
	g.discovery.mu.Unlock()
	go g.runAutomaticDiscovery(id)
	select {
	case <-probeStarted:
	case <-time.After(time.Second):
		t.Fatal("automatic probe did not start")
	}

	ctx, cancel := context.WithCancel(context.Background())
	req := request(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"test"}`)).WithContext(ctx)
	done := make(chan struct{})
	go func() {
		g.ServeHTTP(httptest.NewRecorder(), req)
		close(done)
	}()
	deadline := time.Now().Add(time.Second)
	for !g.automaticWaiter.Load() {
		if time.Now().After(deadline) {
			t.Fatal("client did not become the bounded preemption waiter")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("canceled client remained queued behind automatic cleanup")
	}
	if g.automaticWaiter.Load() {
		t.Fatal("canceled client retained the preemption waiter slot")
	}
}

func TestTimedOutAutomaticDiscoveryDoesNotPollWithoutTraffic(t *testing.T) {
	probeStarted := make(chan struct{}, 1)
	var probes atomic.Int32
	g, _, cfg := discoveryGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probes.Add(1)
		probeStarted <- struct{}{}
		<-r.Context().Done()
	}))
	g.discoveryRoundWait = 40 * time.Millisecond
	g.discoveryProbeWait = 40 * time.Millisecond
	id := discoveryIdentity(*cfg, "upstream-secret", 0)
	chat, responses, err := discoveryRoutes(*cfg)
	if err != nil {
		t.Fatal(err)
	}
	g.discovery.mu.Lock()
	g.discovery.identity = id
	g.discovery.state = DiscoverySnapshot{Status: "idle", Chat: chat, Responses: responses}
	g.discovery.expires = time.Now().Add(discoveryTTL)
	g.discovery.alternate = map[Protocol]bool{}
	g.discovery.mu.Unlock()
	go g.runAutomaticDiscovery(id)
	select {
	case <-probeStarted:
	case <-time.After(time.Second):
		t.Fatal("automatic probe did not start")
	}
	g.discovery.mu.Lock()
	done := g.discovery.autoDone
	g.discovery.mu.Unlock()
	if done == nil {
		t.Fatal("automatic round did not publish its completion barrier")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("automatic round did not obey the injected deadline")
	}
	count := probes.Load()
	time.Sleep(400 * time.Millisecond)
	if probes.Load() != count {
		t.Fatalf("timed-out automatic discovery became a polling loop: before=%d after=%d", count, probes.Load())
	}
}

func TestDiscoveryCredentialIdentityInvalidatesSelectedRoute(t *testing.T) {
	var key atomic.Value
	key.Store("first")
	g, _, _ := discoveryGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/chat/completions" || r.URL.Path == "/v1/responses" {
			w.Header().Set("Allow", "POST")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"error":{"message":"endpoint route not found"}}`)
	}))
	g.Key = func() (string, error) { return key.Load().(string), nil }
	state := g.RefreshOpenAIDiscovery(context.Background())
	if state.Chat.Selected != "alternate" || state.Responses.Selected != "alternate" {
		t.Fatal("test did not establish alternate routes")
	}
	key.Store("second")
	if state = g.OpenAIDiscovery(); state.Status != "idle" {
		t.Fatalf("rotated credential retained stale discovery: %+v", state)
	}
}

func TestDiscoveryAlternateDoesNotMoveModelsFilesOrJobs(t *testing.T) {
	paths := make(chan string, 4)
	g, _, _ := discoveryGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			switch r.URL.Path {
			case "/chat/completions", "/v1/responses":
				w.Header().Set("Allow", "POST")
				w.WriteHeader(http.StatusNoContent)
			default:
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				io.WriteString(w, `{"error":{"message":"endpoint route not found"}}`)
			}
			return
		}
		paths <- r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{}`)
	}))
	state := g.RefreshOpenAIDiscovery(context.Background())
	if state.Chat.Selected != "alternate" || state.Responses.Selected != "alternate" {
		t.Fatalf("fixture did not select alternate generation routes: %+v", state)
	}

	proxy := httptest.NewServer(g)
	defer proxy.Close()
	for _, path := range []string{"/v1/models", "/v1/files", "/v1/fine_tuning/jobs"} {
		res, err := http.DefaultClient.Do(request(http.MethodGet, proxy.URL+path, nil))
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s failed with %d", path, res.StatusCode)
		}
	}
	modelsRequest := httptest.NewRequest(http.MethodGet, "http://localhost/models", nil)
	modelsRequest.Header.Set("Authorization", "Bearer local-secret")
	modelsResponse := httptest.NewRecorder()
	g.ServeModels(modelsResponse, modelsRequest, ProtocolResponses)
	if modelsResponse.Code != http.StatusOK {
		t.Fatalf("Responses model check failed with %d: %s", modelsResponse.Code, modelsResponse.Body.String())
	}

	for _, want := range []string{"/v1/models", "/v1/files", "/v1/fine_tuning/jobs", "/models"} {
		select {
		case got := <-paths:
			if got != want {
				t.Fatalf("unrelated resource moved with generation discovery: got %s want %s", got, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("missing upstream request for %s", want)
		}
	}
}

func TestDiscoveryHasNoWaiterQueueAndDiscardsStaleRevision(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var releaseOnce sync.Once
	stop := func() { releaseOnce.Do(func() { close(release) }) }
	defer stop()
	var requests atomic.Int32
	g, _, _ := discoveryGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusNoContent)
	}))
	var revision atomic.Uint64
	g.ConfigRevision = revision.Load
	first := make(chan DiscoverySnapshot, 1)
	go func() { first <- g.RefreshOpenAIDiscovery(context.Background()) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("probe did not start")
	}

	begin := time.Now()
	concurrent := g.RefreshOpenAIDiscovery(context.Background())
	if time.Since(begin) > 200*time.Millisecond || concurrent.Status != "probing" || concurrent.ConfigRevision != 0 {
		t.Fatalf("concurrent refresh waited or returned the wrong snapshot: elapsed=%s state=%+v", time.Since(begin), concurrent)
	}
	revision.Store(1)
	stale := g.RefreshOpenAIDiscovery(context.Background())
	if stale.Status != "probing" || stale.ConfigRevision != 1 {
		t.Fatalf("changed configuration did not get a current public revision: %+v", stale)
	}
	if queued := g.OpenAIDiscovery(); queued.Status != "probing" || queued.ConfigRevision != 1 {
		t.Fatalf("queued current refresh was not visible as probing: %+v", queued)
	}
	stop()
	select {
	case completed := <-first:
		if completed.ConfigRevision != 1 {
			t.Fatalf("stale probe result was installed: %+v", completed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("probe did not finish")
	}
	deadline := time.Now().Add(time.Second)
	for {
		current := g.OpenAIDiscovery()
		if current.ConfigRevision == 1 && current.CheckedAt != nil && current.Status != "probing" && current.Status != "busy" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("coalesced refresh did not complete: %+v", current)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if count := requests.Load(); count < 4 || count > 5 {
		t.Fatalf("refresh was not coalesced to one current round: requests=%d", count)
	}
}

func TestCancelledRefreshPreservesEarlierEvidence(t *testing.T) {
	var block atomic.Bool
	started := make(chan struct{}, 1)
	g, _, _ := discoveryGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if block.Load() {
			select {
			case started <- struct{}{}:
			default:
			}
			<-r.Context().Done()
			return
		}
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusNoContent)
	}))
	previous := g.RefreshOpenAIDiscovery(context.Background())
	if previous.CheckedAt == nil || previous.Status != "ambiguous" {
		t.Fatalf("fixture did not establish prior evidence: %+v", previous)
	}
	block.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan DiscoverySnapshot, 1)
	go func() { done <- g.RefreshOpenAIDiscovery(ctx) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("replacement refresh did not start")
	}
	cancel()
	select {
	case current := <-done:
		if current.Status != previous.Status || current.CheckedAt == nil || !current.CheckedAt.Equal(*previous.CheckedAt) || current.Chat.Status != previous.Chat.Status || current.Responses.Status != previous.Responses.Status {
			t.Fatalf("cancelled refresh erased prior evidence: before=%+v after=%+v", previous, current)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled refresh did not stop")
	}
}

func TestInvalidateCancelsManualDiscoveryRound(t *testing.T) {
	started := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	g, _, _ := discoveryGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-r.Context().Done()
		cancelled <- struct{}{}
	}))
	done := make(chan DiscoverySnapshot, 1)
	go func() { done <- g.RefreshOpenAIDiscovery(context.Background()) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("manual discovery did not start")
	}
	g.InvalidateOpenAIDiscovery()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("invalidation did not cancel the active probe")
	}
	select {
	case state := <-done:
		if state.Status != "idle" || state.CheckedAt != nil {
			t.Fatalf("cancelled invalidated round published evidence: %+v", state)
		}
	case <-time.After(time.Second):
		t.Fatal("invalidated discovery did not finish")
	}
}

func TestPreemptedAutomaticDiscoveryRearmsAndCompletesOnce(t *testing.T) {
	var probes atomic.Int32
	g, _, cfg := discoveryGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probes.Add(1)
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusNoContent)
	}))
	id := discoveryIdentity(*cfg, "upstream-secret", 0)
	g.observeOpenAIRequest(*cfg, 0, "upstream-secret", ProtocolResponses, false, http.StatusOK, true)
	if g.preemptAutomaticDiscovery() != nil {
		t.Fatal("timer-only automatic discovery unexpectedly had a running round")
	}
	g.observeOpenAIRequest(*cfg, 0, "upstream-secret", ProtocolResponses, false, http.StatusOK, true)
	deadline := time.Now().Add(2 * time.Second)
	for {
		g.discovery.mu.Lock()
		completed := g.discovery.autoCompleted
		g.discovery.mu.Unlock()
		if completed == id {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("automatic discovery was not rearmed: probes=%d", probes.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if count := probes.Load(); count != 4 {
		t.Fatalf("automatic discovery did not run exactly one bounded round: %d", count)
	}
	time.Sleep(400 * time.Millisecond)
	if count := probes.Load(); count != 4 {
		t.Fatalf("automatic discovery became a polling loop: %d", count)
	}
}

func TestLatePassiveSuccessCannotReplaceCurrentConfigOrCredentialState(t *testing.T) {
	for _, change := range []string{"config", "credential"} {
		t.Run(change, func(t *testing.T) {
			started := make(chan struct{}, 1)
			release := make(chan struct{})
			var posts atomic.Int32
			g, _, initial := discoveryGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				if posts.Add(1) == 1 {
					started <- struct{}{}
					<-release
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"id":"resp","object":"response","status":"completed","usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
			}))

			var stateMu sync.RWMutex
			stateCfg, revision, key := *initial, uint64(0), "upstream-secret"
			snapshot := func() (config.Host, uint64) {
				stateMu.RLock()
				defer stateMu.RUnlock()
				return stateCfg, revision
			}
			g.ConfigSnapshot = snapshot
			g.Config = func() config.Host { cfg, _ := snapshot(); return cfg }
			g.ConfigRevision = func() uint64 { _, rev := snapshot(); return rev }
			g.Key = func() (string, error) {
				stateMu.RLock()
				defer stateMu.RUnlock()
				return key, nil
			}

			proxy := httptest.NewServer(g)
			defer proxy.Close()
			doGeneration := func() error {
				r := request(http.MethodPost, proxy.URL+"/v1/responses", strings.NewReader(`{"model":"test"}`))
				res, err := http.DefaultClient.Do(r)
				if err != nil {
					return err
				}
				_, err = io.Copy(io.Discard, res.Body)
				closeErr := res.Body.Close()
				if err != nil {
					return err
				}
				return closeErr
			}

			firstDone := make(chan error, 1)
			go func() { firstDone <- doGeneration() }()
			select {
			case <-started:
			case <-time.After(time.Second):
				t.Fatal("first generation did not start")
			}
			stateMu.Lock()
			if change == "config" {
				stateCfg.UpstreamURL += "/new"
				revision++
			} else {
				key = "rotated-secret"
			}
			currentCfg, currentRevision, currentKey := stateCfg, revision, key
			stateMu.Unlock()

			if err := doGeneration(); err != nil {
				t.Fatal(err)
			}
			expectedIdentity := discoveryIdentity(currentCfg, currentKey, currentRevision)
			deadline := time.Now().Add(time.Second)
			for {
				current := g.OpenAIDiscovery()
				g.discovery.mu.Lock()
				identity := g.discovery.identity
				g.discovery.mu.Unlock()
				if current.Responses.Verified && identity == expectedIdentity {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("current request did not establish discovery state: %+v", current)
				}
				time.Sleep(5 * time.Millisecond)
			}
			g.preemptAutomaticDiscovery()
			close(release)
			if err := <-firstDone; err != nil {
				t.Fatal(err)
			}

			stableUntil := time.Now().Add(100 * time.Millisecond)
			for time.Now().Before(stableUntil) {
				g.discovery.mu.Lock()
				identity := g.discovery.identity
				storedRevision := g.discovery.state.ConfigRevision
				g.discovery.mu.Unlock()
				if identity != expectedIdentity || storedRevision != currentRevision {
					t.Fatalf("late request replaced current discovery state: identity_match=%t revision=%d want=%d", identity == expectedIdentity, storedRevision, currentRevision)
				}
				time.Sleep(5 * time.Millisecond)
			}
		})
	}
}

func TestPassiveVerificationRequiresNativeTerminalAndNeverReplays(t *testing.T) {
	var posts atomic.Int32
	g, up, _ := discoveryGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts.Add(1)
			if r.URL.Path != "/responses" {
				t.Errorf("unexpected Responses path %s", r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"id":"resp","object":"response","status":"completed","usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	proxy := httptest.NewServer(g)
	defer proxy.Close()
	r := request(http.MethodPost, proxy.URL+"/v1/responses", strings.NewReader(`{"model":"test"}`))
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, res.Body)
	res.Body.Close()
	if posts.Load() != 1 {
		t.Fatalf("generation replayed: posts=%d upstream=%s", posts.Load(), up.URL)
	}
	deadline := time.Now().Add(time.Second)
	for {
		state := g.OpenAIDiscovery()
		if state.Responses.Verified && state.Responses.Status == "verified" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("native terminal did not verify Responses: %+v", state.Responses)
		}
		time.Sleep(5 * time.Millisecond)
	}
	g.preemptAutomaticDiscovery()
	refreshed := g.RefreshOpenAIDiscovery(context.Background())
	if !refreshed.Responses.Verified || refreshed.Responses.Status != "verified" || posts.Load() != 1 {
		t.Fatalf("OPTIONS refresh erased passive evidence or replayed generation: state=%+v posts=%d", refreshed.Responses, posts.Load())
	}
}

func TestPassiveChatVerificationRequiresNativeCompletionShape(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		verified   bool
	}{
		{"native", `{"id":"chatcmpl-1","object":"chat.completion","model":"test","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`, true},
		{"generic-json", `{"ok":true}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, _, _ := discoveryGateway(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, tc.body)
			}))
			proxy := httptest.NewServer(g)
			defer proxy.Close()
			res, err := http.DefaultClient.Do(request(http.MethodPost, proxy.URL+"/v1/chat/completions", strings.NewReader(`{"model":"test"}`)))
			if err != nil {
				t.Fatal(err)
			}
			io.Copy(io.Discard, res.Body)
			res.Body.Close()
			deadline := time.Now().Add(time.Second)
			for {
				state := g.OpenAIDiscovery()
				if state.Chat.Status != "idle" {
					if state.Chat.Verified != tc.verified {
						t.Fatalf("chat verification mismatch: %+v", state.Chat)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("chat observation did not settle: %+v", state.Chat)
				}
				time.Sleep(5 * time.Millisecond)
			}
			if done := g.preemptAutomaticDiscovery(); done != nil {
				select {
				case <-done:
				case <-time.After(time.Second):
					t.Fatal("automatic discovery did not stop")
				}
			}
		})
	}
}
