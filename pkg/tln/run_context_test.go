package tln_test

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/opentalon/tln-language/pkg/factstore"
	"github.com/opentalon/tln-language/pkg/tln"
)

// recordingStore wraps a MemoryStore and records the run context
// (factstore.RunContext) each store call saw — the view a backend scoping by
// context (e.g. per tenant) has of the run.
type recordingStore struct {
	*factstore.MemoryStore
	mu   sync.Mutex
	seen map[string][]map[string]any // method → run context per call

	legacyLastWritten int
}

func newRecordingStore() *recordingStore {
	return &recordingStore{MemoryStore: factstore.NewMemoryStore(), seen: map[string][]map[string]any{}}
}

func (r *recordingStore) record(method string, ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen[method] = append(r.seen[method], factstore.RunContext(ctx))
}

func (r *recordingStore) Query(ctx context.Context, q factstore.Query) ([][]any, error) {
	r.record("Query", ctx)
	return r.MemoryStore.Query(ctx, q)
}

func (r *recordingStore) QueryAsOf(ctx context.Context, q factstore.Query, asOf time.Time) ([][]any, error) {
	r.record("QueryAsOf", ctx)
	return r.MemoryStore.QueryAsOf(ctx, q, asOf)
}

func (r *recordingStore) Assert(ctx context.Context, facts []factstore.Fact) error {
	r.record("Assert", ctx)
	return r.MemoryStore.Assert(ctx, facts)
}

func (r *recordingStore) Retract(ctx context.Context, p factstore.RetractPattern) error {
	r.record("Retract", ctx)
	return r.MemoryStore.Retract(ctx, p)
}

func (r *recordingStore) LastWrittenContext(ctx context.Context, recordID, attribute string) (time.Time, bool) {
	r.record("LastWrittenContext", ctx)
	return r.MemoryStore.LastWritten(recordID, attribute)
}

// LastWritten is the legacy ctx-free form; counted so a test can prove the
// executor prefers LastWrittenContext.
func (r *recordingStore) LastWritten(recordID, attribute string) (time.Time, bool) {
	r.mu.Lock()
	r.legacyLastWritten++
	r.mu.Unlock()
	return r.MemoryStore.LastWritten(recordID, attribute)
}

var (
	_ factstore.FactStore        = (*recordingStore)(nil)
	_ factstore.TimeTraveler     = (*recordingStore)(nil)
	_ factstore.FreshnessContext = (*recordingStore)(nil)
	_ factstore.Freshness        = (*recordingStore)(nil)
)

// A program touching the store every way a run can: rule queries, an
// enrich (staleness check + assert of the refreshed value), and a
// `was … ago` time-travel read.
const runContextProgram = `
enrich "Refresh load" {
  for records where type == "session"
  stale_after 1 hour
  tool "coach" "load" {
    athlete context.athlete_id
    label "load for {context.athlete_id}"
  }
  update attr "load" from result.load
}

rule "Flag overload" {
  for records where type == "session" and attr "load" > 100
  do comment "coach" "overload for {context.athlete_id}"
}

rule "Regressed" {
  for records where type == "session" and was (attr "status" == "ok") 30 days ago
  do comment "coach" "regressed"
}
`

func seedSessions(t *testing.T, store *recordingStore) {
	t.Helper()
	store.SetClock(func() time.Time { return time.Now().Add(-48 * time.Hour) })
	if err := store.MemoryStore.Assert(context.Background(), []factstore.Fact{
		{RecordID: "1", Attribute: ":record/type", Value: "session"},
		{RecordID: "1", Attribute: ":attr/load", Value: 10.0},
		{RecordID: "1", Attribute: ":attr/status", Value: "ok"},
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	store.SetClock(time.Now)
}

func TestRun_WithContext_ReachesEveryStoreCall(t *testing.T) {
	store := newRecordingStore()
	seedSessions(t, store)
	caller := &mockCaller{handler: func(_, _ string, _ map[string]any) (any, error) {
		return map[string]any{"load": 150.0}, nil
	}}
	want := map[string]any{"athlete_id": "athlete-17"}

	res, err := tln.Run(context.Background(), runContextProgram,
		tln.WithFactStore(store), tln.WithToolResolver(caller), tln.WithContext(want))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	for _, m := range []string{"Query", "QueryAsOf", "Assert", "LastWrittenContext"} {
		calls := store.seen[m]
		if len(calls) == 0 {
			t.Errorf("%s: never called — program should exercise it", m)
			continue
		}
		for i, got := range calls {
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s call %d saw run context %v, want %v", m, i, got, want)
			}
		}
	}
	if store.legacyLastWritten != 0 {
		t.Errorf("legacy LastWritten called %d times; FreshnessContext must be preferred", store.legacyLastWritten)
	}

	// The tool arg and its template read the same values.
	if len(caller.calls) != 1 {
		t.Fatalf("enrich calls = %d, want 1", len(caller.calls))
	}
	args := caller.calls[0].Args
	if args["athlete"] != "athlete-17" || args["label"] != "load for athlete-17" {
		t.Errorf("enrich args = %v, want athlete/label from context", args)
	}

	// A rule action template renders {context.*}.
	var overload *tln.Action
	for i := range res.Actions {
		if res.Actions[i].Rule == "Flag overload" {
			overload = &res.Actions[i]
		}
	}
	if overload == nil || !reflect.DeepEqual(overload.Args, []any{"coach", "overload for athlete-17"}) {
		t.Errorf("overload action = %+v, want comment rendered from context", overload)
	}
}

func TestRun_NoContext_StoresSeeNone(t *testing.T) {
	store := newRecordingStore()
	seedSessions(t, store)
	caller := &mockCaller{handler: func(_, _ string, _ map[string]any) (any, error) {
		return map[string]any{"load": 150.0}, nil
	}}
	if _, err := tln.Run(context.Background(), runContextProgram,
		tln.WithFactStore(store), tln.WithToolResolver(caller)); err != nil {
		t.Fatalf("Run: %v", err)
	}
	for m, calls := range store.seen {
		for i, got := range calls {
			if got != nil {
				t.Errorf("%s call %d saw run context %v, want none", m, i, got)
			}
		}
	}
	if got := caller.calls[0].Args["athlete"]; got != nil {
		t.Errorf("context.athlete_id without a context = %v, want nil", got)
	}
	if got := caller.calls[0].Args["label"]; got != "load for {context.athlete_id}" {
		t.Errorf("label without a context = %v, want the template verbatim", got)
	}
}

// A run context the host put on ctx itself (factstore.WithRunContext)
// applies when WithContext is not given; WithContext replaces it.
func TestRun_RunContextFromCtxAndOverride(t *testing.T) {
	const src = `
rule "Any" {
  for records where type == "session"
  do comment "coach" "{context.athlete_id}"
}`
	store := newRecordingStore()
	seedSessions(t, store)
	ctx := factstore.WithRunContext(context.Background(), map[string]any{"athlete_id": "from-ctx"})

	res, err := tln.Run(ctx, src, tln.WithFactStore(store))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := res.Actions[0].Args[1]; got != "from-ctx" {
		t.Errorf("ctx run context: got %v, want from-ctx", got)
	}

	res, err = tln.Run(ctx, src, tln.WithFactStore(store), tln.WithContext(map[string]any{"athlete_id": "from-option"}))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := res.Actions[0].Args[1]; got != "from-option" {
		t.Errorf("WithContext override: got %v, want from-option", got)
	}
}

// Legacy Freshness-only stores keep working unchanged.
type freshnessOnlyStore struct {
	*factstore.MemoryStore
	calls int
}

func (f *freshnessOnlyStore) LastWritten(recordID, attribute string) (time.Time, bool) {
	f.calls++
	return f.MemoryStore.LastWritten(recordID, attribute)
}

func TestRun_FreshnessStillUsedWithoutFreshnessContext(t *testing.T) {
	store := &freshnessOnlyStore{MemoryStore: factstore.NewMemoryStore()}
	if err := store.Assert(context.Background(), []factstore.Fact{
		{RecordID: "1", Attribute: ":record/type", Value: "session"},
		{RecordID: "1", Attribute: ":attr/load", Value: 10.0},
	}); err != nil {
		t.Fatal(err)
	}
	const src = `
enrich "Refresh load" {
  for records where type == "session"
  stale_after 1 hour
  tool "coach" "load" { id attr "load" }
  update attr "load" from result.load
}`
	caller := &mockCaller{}
	if _, err := tln.Run(context.Background(), src, tln.WithFactStore(store), tln.WithToolResolver(caller),
		tln.WithContext(map[string]any{"athlete_id": "a"})); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if store.calls == 0 {
		t.Fatal("Freshness.LastWritten not consulted")
	}
	if len(caller.calls) != 0 {
		t.Fatalf("fresh fact refreshed anyway: %d calls", len(caller.calls))
	}
}

// context.<key> in rule and detect selectors narrows to the host's value,
// and a missing value matches nothing (fail closed) rather than everything.
func TestRun_ContextInSelectors(t *testing.T) {
	const src = `
rule "Mine" {
  for records where type == "session" and attr "athlete" == context.athlete_id
  do comment "coach" "{attr.athlete}"
}

detect "Mine detected" {
  for records where type == "session" and attr "athlete" == context.athlete_id
  flag matching items
  label "{attr.athlete}"
  priority HIGH
}`
	store := tln.NewMemoryStore()
	if err := store.Assert(context.Background(), []tln.Fact{
		{RecordID: "1", Attribute: ":record/type", Value: "session"},
		{RecordID: "1", Attribute: ":attr/athlete", Value: "athlete-17"},
		{RecordID: "2", Attribute: ":record/type", Value: "session"},
		{RecordID: "2", Attribute: ":attr/athlete", Value: "athlete-42"},
	}); err != nil {
		t.Fatal(err)
	}

	res, err := tln.Run(context.Background(), src, tln.WithFactStore(store),
		tln.WithContext(map[string]any{"athlete_id": "athlete-42"}))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Actions) != 1 || res.Actions[0].EntityID != 2 {
		t.Errorf("rule actions = %+v, want only entity 2", res.Actions)
	}
	if got := res.Blocks["Mine detected"].Flagged; len(got) != 1 {
		t.Errorf("detect flagged = %v, want only entity 2", got)
	}

	res, err = tln.Run(context.Background(), src, tln.WithFactStore(store))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Actions) != 0 {
		t.Errorf("no context: rule actions = %+v, want none", res.Actions)
	}
	if got := res.Blocks["Mine detected"].Flagged; len(got) != 0 {
		t.Errorf("no context: detect flagged = %v, want none", got)
	}
}

func TestRunWorkflow_WithContext(t *testing.T) {
	const src = `
workflow "notify" {
  step "send" {
    tool "msg" "send" {
      to context.user.email
      text "Hello {context.name}"
      who concat("user:", context.name)
    }
  }
  step "admin" depends_on "send" {
    when context.role == "admin"
    tool "msg" "audit" { by context.name }
  }
}`
	run := func(values map[string]any) []mcpCall {
		mock := &mockCaller{}
		if _, err := tln.RunWorkflow(context.Background(), src, tln.WithToolResolver(mock), tln.WithContext(values)); err != nil {
			t.Fatalf("RunWorkflow: %v", err)
		}
		return mock.calls
	}

	calls := run(map[string]any{"name": "Ada", "role": "admin", "user": map[string]any{"email": "ada@example.com"}})
	if len(calls) != 2 {
		t.Fatalf("calls = %+v, want send + audit", calls)
	}
	want := map[string]any{"to": "ada@example.com", "text": "Hello Ada", "who": "user:Ada"}
	if !reflect.DeepEqual(calls[0].Args, want) {
		t.Errorf("send args = %v, want %v", calls[0].Args, want)
	}
	if calls[1].Args["by"] != "Ada" {
		t.Errorf("audit args = %v", calls[1].Args)
	}

	if calls := run(map[string]any{"name": "Bob", "role": "viewer"}); len(calls) != 1 {
		t.Errorf("guard on context.role: calls = %+v, want only send", calls)
	}
}

func TestSession_WithContext(t *testing.T) {
	const src = `
on change attr "load" { workflow "ack" }
workflow "ack" {
  step "ack" { tool "coach" "ack" { athlete context.athlete_id } }
}`
	mock := &mockCaller{}
	s, err := tln.NewSession(src, tln.WithToolResolver(mock), tln.WithContext(map[string]any{"athlete_id": "default"}))
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer s.Close()

	// The first assert of a cell is not a change; the second one fires.
	fact := func(v int) []tln.Fact {
		return []tln.Fact{{RecordID: "1", Attribute: "load", Value: v}}
	}
	if _, err := s.Assert(context.Background(), fact(1)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Assert(context.Background(), fact(2)); err != nil {
		t.Fatal(err)
	}
	perCall := factstore.WithRunContext(context.Background(), map[string]any{"athlete_id": "per-call"})
	if _, err := s.Assert(perCall, fact(3)); err != nil {
		t.Fatal(err)
	}
	var got []any
	for _, c := range mock.calls {
		got = append(got, c.Args["athlete"])
	}
	if want := []any{"default", "per-call"}; !reflect.DeepEqual(got, want) {
		t.Errorf("athlete args = %v, want %v", got, want)
	}
}

func TestWithRunContext_CopiesValues(t *testing.T) {
	values := map[string]any{"tenant": "a"}
	ctx := factstore.WithRunContext(context.Background(), values)
	values["tenant"] = "b"
	if v, ok := factstore.ContextValue(ctx, "tenant"); !ok || v != "a" {
		t.Errorf("ContextValue = %v, %v; want a, true", v, ok)
	}
	if _, ok := factstore.ContextValue(context.Background(), "tenant"); ok {
		t.Error("ContextValue on a bare ctx reported a value")
	}
	if factstore.RunContext(context.Background()) != nil {
		t.Error("RunContext on a bare ctx is non-nil")
	}
}
