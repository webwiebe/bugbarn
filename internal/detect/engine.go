package detect

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/wiebe-xyz/bugbarn/internal/hostmetrics"
	"github.com/wiebe-xyz/bugbarn/internal/secnorm"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// MaxGroups caps the security groups tracked at once (see lru).
const MaxGroups = 50_000

// forgetHostAfter drops a silent host from heartbeat tracking, so a retired
// machine fires once and is then forgotten.
const forgetHostAfter = 7 * 24 * time.Hour

// Detection is one rule hit, handed to the emitter.
type Detection struct {
	Rule  Rule
	Group []KV // GroupBy fields in rule order; host and metric for metric rules
	At    time.Time
	Count int     // records in the window (security)
	Value float64 // series value (metrics) or seconds silent (heartbeat)
	Limit float64 // effective threshold
	// Sample is the message of the record that tipped the count.
	Sample string
}

// KV is one group field.
type KV struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// GroupKey is the stable identity of the detection's group.
func (d Detection) GroupKey() string {
	parts := make([]string, len(d.Group))
	for i, kv := range d.Group {
		parts[i] = kv.Key + "=" + kv.Value
	}
	return strings.Join(parts, ",")
}

var detectionCounter, excludedCounter metric.Int64Counter

func init() {
	excludedCounter, _ = tracing.Meter().Int64Counter(
		"bugbarn.detect.excluded",
		metric.WithDescription("Records a rule's exclude list kept out of its count, by rule."),
		metric.WithUnit("{record}"),
	)
	detectionCounter, _ = tracing.Meter().Int64Counter(
		"bugbarn.detect.detections",
		metric.WithDescription("Detections fired, by rule and outcome (queued, dropped)."),
		metric.WithUnit("{detection}"),
	)
}

// Engine evaluates rules against telemetry. It implements telemetry.Observer
// and is safe for concurrent use.
type Engine struct {
	mu      sync.Mutex
	rules   []Rule
	groups  *lru
	series  map[string]*seriesState // rule\x00host\x00metric
	hosts   map[string]*hostState
	out     chan Detection
	log     *slog.Logger
	now     func() time.Time
	started time.Time
	stalled bool
	dropped int
}

type seriesState struct {
	since     time.Time // first sample past the threshold; zero when below
	lastFired time.Time
}

type hostState struct {
	cores    int
	lastSeen time.Time
	silent   map[string]bool // heartbeat rule IDs that fired for this silence
}

// NewEngine returns an engine with the given rules whose detections go to a
// channel of the given capacity (see Detections).
func NewEngine(rules []Rule, buffer int, log *slog.Logger) *Engine {
	return &Engine{
		rules:   rules,
		groups:  newLRU(MaxGroups),
		series:  map[string]*seriesState{},
		hosts:   map[string]*hostState{},
		out:     make(chan Detection, buffer),
		log:     log.With("component", "detect"),
		now:     time.Now,
		started: time.Now().UTC(),
	}
}

// Detections is the stream the emitter drains.
func (e *Engine) Detections() <-chan Detection { return e.out }

// SetRules swaps the rule set. Window counts and metric state start over, so
// an edited threshold never acts on counts gathered under the old one.
func (e *Engine) SetRules(rules []Rule) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.rules = rules
	e.groups.reset()
	e.series = map[string]*seriesState{}
}

// Rules returns the active rule set.
func (e *Engine) Rules() []Rule {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]Rule(nil), e.rules...)
}

// seedAlreadySilent is how long a seeded host must have been silent for the
// previous writer to have reported it already. A restart takes minutes, so a
// host whose last report is older than this went quiet while the old process
// was still running and raised its alert then; raising it again on every
// restart files a new event for a retired hostname (a Mac that reports as
// mini.local one day and mini.localdomain the next) on each deploy.
const seedAlreadySilent = 3 * time.Hour

// minHostsForStall is how many known hosts it takes to read "nothing has
// reported" as the receiving side being behind. With fewer, hosts that die
// together cannot be told apart from a stalled writer.
const minHostsForStall = 3

// SeedHosts tells the heartbeat about hosts known from before a restart, so a
// host that died while the writer was down still gets reported. A host that
// was already silent for seedAlreadySilent is seeded as reported: it fires
// again only after it has reported and gone quiet once more.
func (e *Engine) SeedHosts(hosts []hostmetrics.HostInfo) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now().UTC()
	for _, h := range hosts {
		e.touchHost(h)
		st := e.hosts[h.Host]
		if st == nil || now.Sub(st.lastSeen) <= seedAlreadySilent {
			continue
		}
		for _, r := range e.rules {
			if r.Track == TrackHeartbeat {
				st.silent[r.ID] = true
			}
		}
	}
}

// ObserveSecurity counts each record against every enabled security rule.
func (e *Engine) ObserveSecurity(ctx context.Context, recs []secnorm.Record) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now().UTC()
	for _, r := range e.rules {
		if !r.Enabled || r.Track != TrackSecurity {
			continue
		}
		for i := range recs {
			if !matchAll(r.Match, &recs[i]) {
				continue
			}
			if excluded(r.Exclude, &recs[i]) {
				e.noteExcluded(ctx, r, &recs[i])
				continue
			}
			e.countRecord(ctx, r, &recs[i], now)
		}
	}
}

// excluded reports whether rec matches any of the exclusion conditions.
func excluded(conds []Cond, rec *secnorm.Record) bool {
	for _, c := range conds {
		v, _ := rec.Field(c.Field)
		if c.matches(v) {
			return true
		}
	}
	return false
}

// noteExcluded keeps an excluded record visible: it is counted per rule and
// logged at debug, but never reaches the window.
func (e *Engine) noteExcluded(ctx context.Context, r Rule, rec *secnorm.Record) {
	excludedCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("rule", r.ID)))
	e.log.Debug("detect: record excluded by rule", "rule", r.ID, "src_ip", rec.SrcIP,
		"request_host", rec.RequestHost, "status", rec.Status)
}

func matchAll(conds []Cond, rec *secnorm.Record) bool {
	for _, c := range conds {
		v, _ := rec.Field(c.Field)
		if !c.matches(v) {
			return false
		}
	}
	return true
}

func (e *Engine) countRecord(ctx context.Context, r Rule, rec *secnorm.Record, now time.Time) {
	group := make([]KV, len(r.GroupBy))
	var key strings.Builder
	key.WriteString(r.ID)
	for i, f := range r.GroupBy {
		v, _ := rec.Field(f)
		group[i] = KV{Key: f, Value: v}
		key.WriteByte(0)
		key.WriteString(v)
	}
	// A timestamp from the future (clock skew) would push the window ahead
	// and hide later records; cap it at now.
	ts := rec.TS
	if ts.IsZero() || ts.After(now) {
		ts = now
	}
	c := e.groups.get(key.String(), r.Window.D())
	n := c.add(ts)
	if float64(n) < r.Threshold || !cooledDown(c.lastFired, ts, r.Cooldown.D()) {
		return
	}
	c.lastFired = ts
	e.emit(ctx, Detection{Rule: r, Group: group, At: ts, Count: n, Limit: r.Threshold, Sample: rec.Message})
}

func cooledDown(last, at time.Time, cooldown time.Duration) bool {
	return last.IsZero() || at.Sub(last) >= cooldown
}

// ObserveMetrics updates host liveness and evaluates metric rules.
func (e *Engine) ObserveMetrics(ctx context.Context, samples []hostmetrics.Sample, hosts []hostmetrics.HostInfo) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, h := range hosts {
		e.touchHost(h)
	}
	for _, r := range e.rules {
		if !r.Enabled || r.Track != TrackMetrics {
			continue
		}
		for _, s := range samples {
			if r.matchesMetric(s.Metric) && r.matchesHost(s.Host) {
				e.evalSample(ctx, r, s)
			}
		}
	}
}

func (e *Engine) touchHost(h hostmetrics.HostInfo) {
	if h.Host == "" {
		return
	}
	st := e.hosts[h.Host]
	if st == nil {
		st = &hostState{silent: map[string]bool{}}
		e.hosts[h.Host] = st
	}
	if h.Cores > 0 {
		st.cores = h.Cores
	}
	if h.LastSeen.After(st.lastSeen) {
		st.lastSeen = h.LastSeen
		clear(st.silent)
	}
}

func (e *Engine) evalSample(ctx context.Context, r Rule, s hostmetrics.Sample) {
	limit, ok := e.limitFor(r, s.Host)
	if !ok {
		return
	}
	key := r.ID + "\x00" + s.Host + "\x00" + s.Metric
	st := e.series[key]
	if st == nil {
		st = &seriesState{}
		e.series[key] = st
	}
	if !beyond(r.Op, s.Value, limit) {
		st.since = time.Time{}
		return
	}
	if st.since.IsZero() || s.TS.Before(st.since) {
		st.since = s.TS
	}
	if s.TS.Sub(st.since) < r.For.D() || !cooledDown(st.lastFired, s.TS, r.Cooldown.D()) {
		return
	}
	st.lastFired = s.TS
	e.emit(ctx, Detection{
		Rule:  r,
		Group: []KV{{Key: "host", Value: s.Host}, {Key: "metric", Value: s.Metric}},
		At:    s.TS, Value: s.Value, Limit: limit,
		Sample: fmt.Sprintf("%s on %s is %.4g (limit %.4g) for %s", s.Metric, s.Host, s.Value, limit,
			s.TS.Sub(st.since).Round(time.Second)),
	})
}

// limitFor is the rule's threshold for host; false when it is per core and
// the host's core count is unknown.
func (e *Engine) limitFor(r Rule, host string) (float64, bool) {
	if !r.PerCore {
		return r.Threshold, true
	}
	h := e.hosts[host]
	if h == nil || h.cores == 0 {
		return 0, false
	}
	return r.Threshold * float64(h.cores), true
}

func beyond(op string, v, limit float64) bool {
	return (op == "gt" && v > limit) || (op == "lt" && v < limit)
}

// CheckHeartbeats fires each heartbeat rule once for every host silent longer
// than its window. Call it periodically (RunHeartbeat does).
func (e *Engine) CheckHeartbeats(ctx context.Context) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now().UTC()
	if e.holdForStall(ctx, now) {
		return
	}
	for host, st := range e.hosts {
		silence := now.Sub(st.lastSeen)
		// Silence counts from engine start, or the end of a receiving stall, at
		// the earliest: after a writer restart the consumer is still draining what the agents sent while
		// it was down, and every host would look silent until it catches up.
		if alive := now.Sub(e.started); silence > alive && silence <= forgetHostAfter {
			silence = alive
		}
		if silence > forgetHostAfter {
			e.forgetHost(host)
			continue
		}
		for _, r := range e.rules {
			if !r.Enabled || r.Track != TrackHeartbeat || silence <= r.Window.D() || st.silent[r.ID] || !r.matchesHost(host) {
				continue
			}
			st.silent[r.ID] = true
			e.emit(ctx, Detection{
				Rule: r, Group: []KV{{Key: "host", Value: host}}, At: now,
				Value: silence.Seconds(), Limit: r.Window.D().Seconds(),
				Sample: fmt.Sprintf("%s last reported %s ago (at %s)", host,
					silence.Round(time.Second), st.lastSeen.Format(time.RFC3339)),
			})
		}
	}
}

// holdForStall reports whether heartbeat alerts must wait because nothing is
// arriving, and restarts the silence clock once it is over.
func (e *Engine) holdForStall(ctx context.Context, now time.Time) bool {
	if e.receivingStalled(now) {
		if !e.stalled {
			e.stalled = true
			e.log.WarnContext(ctx, "no host has reported, holding heartbeat alerts", "hosts", len(e.hosts))
		}
		return true
	}
	if e.stalled {
		// What queued up during the stall is still arriving, as after a restart.
		e.stalled = false
		e.started = now
	}
	return false
}

// receivingStalled reports whether even the most recently heard host is older
// than half the shortest heartbeat window. Hosts report every few seconds, so
// that means telemetry is not reaching the engine (#295: the writer's VM froze
// and every server was reported silent).
func (e *Engine) receivingStalled(now time.Time) bool {
	if len(e.hosts) < minHostsForStall {
		return false
	}
	var window time.Duration
	for _, r := range e.rules {
		if r.Enabled && r.Track == TrackHeartbeat && (window == 0 || r.Window.D() < window) {
			window = r.Window.D()
		}
	}
	var newest time.Time
	for _, st := range e.hosts {
		if st.lastSeen.After(newest) {
			newest = st.lastSeen
		}
	}
	// Hosts all older than forgetHostAfter are retired, and must still be forgotten.
	age := now.Sub(newest)
	return window > 0 && age > window/2 && age <= forgetHostAfter
}

func (e *Engine) forgetHost(host string) {
	delete(e.hosts, host)
	for key := range e.series {
		if strings.Contains(key, "\x00"+host+"\x00") {
			delete(e.series, key)
		}
	}
}

// RunHeartbeat checks heartbeats every interval until ctx ends.
func (e *Engine) RunHeartbeat(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			e.CheckHeartbeats(ctx)
		}
	}
}

// emit queues a detection without blocking ingest. A full queue means the
// emitter is stuck; the detection is lost, which is worth an error.
func (e *Engine) emit(ctx context.Context, d Detection) {
	select {
	case e.out <- d:
		detectionCounter.Add(ctx, 1, metric.WithAttributes(
			attribute.String("rule", d.Rule.ID), attribute.String("outcome", "queued")))
	default:
		e.dropped++
		detectionCounter.Add(ctx, 1, metric.WithAttributes(
			attribute.String("rule", d.Rule.ID), attribute.String("outcome", "dropped")))
		e.log.Error("detection dropped: emitter queue full", "rule", d.Rule.ID, "group", d.GroupKey(), "dropped_total", e.dropped)
	}
}
