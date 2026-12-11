package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	netdicom "github.com/algm/go-netdicom"
)

// listerOf is a studySeriesLister answering from a map of series descriptions;
// a study missing from it fails.
func listerOf(descriptions map[string][]string) studySeriesLister {
	return func(_ context.Context, uids []string, done func(int, []FindResult, error)) {
		for i := len(uids) - 1; i >= 0; i-- { // not in order: the search must not rely on it
			descs, ok := descriptions[uids[i]]
			if !ok {
				done(i, nil, errors.New("refused "+uids[i]))
				continue
			}
			var series []FindResult
			for _, d := range descs {
				series = append(series, FindResult{StudyInstanceUID: uids[i], SeriesDescription: d})
			}
			done(i, series, nil)
		}
	}
}

func TestSearchSeries(t *testing.T) {
	studies := []FindResult{
		{StudyInstanceUID: "A"}, {StudyInstanceUID: "B"}, {StudyInstanceUID: "C"}, {StudyInstanceUID: "D"},
	}
	list := listerOf(map[string][]string{
		"A": {"Localizer", "Sag T1 MPRAGE iso"},
		"B": {"Axial", ""},
		"D": {"mprage", "Resting state"},
	})
	var progress [][2]int
	kept, found := searchSeries(context.Background(), list, studies, newDescriptionFilter("MPrage"),
		func(done, matched int) { progress = append(progress, [2]int{done, matched}) })

	var uids []string
	for _, s := range kept {
		uids = append(uids, s.StudyInstanceUID)
	}
	if want := []string{"A", "D"}; !slices.Equal(uids, want) {
		t.Errorf("studies kept %v, want %v, in the order given", uids, want)
	}
	if len(found.series) != 2 || len(found.series["A"]) != 2 || len(found.series["D"]) != 2 {
		t.Errorf("series %v, want both series of A and of D", found.series)
	}
	if found.unchecked != 1 || found.err == nil || found.err.Error() != "refused C" {
		t.Errorf("unchecked %d (%v), want 1: refused C", found.unchecked, found.err)
	}
	if found.blank {
		t.Error("blank set although series had descriptions")
	}
	if want := [][2]int{{1, 1}, {2, 1}, {3, 1}, {4, 2}}; !slices.Equal(progress, want) {
		t.Errorf("progress %v, want %v", progress, want)
	}
}

func TestSearchSeriesBlankDescriptions(t *testing.T) {
	studies := []FindResult{{StudyInstanceUID: "A"}, {StudyInstanceUID: "B"}}
	f := newDescriptionFilter("chest")
	for _, c := range []struct {
		name  string
		descs map[string][]string
		want  bool
	}{
		{"no series described", map[string][]string{"A": {"", " "}, "B": {""}}, true},
		{"one described", map[string][]string{"A": {"", "Axial"}, "B": {""}}, false},
		{"no series at all", map[string][]string{"A": nil, "B": nil}, false},
		{"nothing listed", nil, false},
	} {
		kept, found := searchSeries(context.Background(), listerOf(c.descs), studies, f, nil)
		if found.blank != c.want || len(kept) != 0 {
			t.Errorf("%s: blank %v with %d kept, want %v with none", c.name, found.blank, len(kept), c.want)
		}
	}
}

func TestSeriesSearchTargets(t *testing.T) {
	for _, c := range []struct{ n, limit, groups, largest int }{
		{0, 4, 0, 0},
		{50, 1, 1, 50},  // one association: one group
		{5, 4, 1, 5},    // too few to be worth several
		{20, 4, 3, 8},   // the smallest group
		{100, 4, 8, 13}, // two groups per association
	} {
		groups := seriesSearchTargets(c.n, c.limit)
		largest := 0
		for _, g := range groups {
			largest = max(largest, len(g))
		}
		if len(groups) != c.groups || largest != c.largest {
			t.Errorf("%d studies over %d: %d groups of up to %d, want %d of up to %d",
				c.n, c.limit, len(groups), largest, c.groups, c.largest)
		}
		for i, idx := range slices.Concat(groups...) {
			if i != idx {
				t.Fatalf("%d studies over %d: groups %v do not cover every study once", c.n, c.limit, groups)
			}
		}
	}
}

// seriesSearchPACS is a fakePACS with nothing but series lists to serve, and
// what it saw.
type seriesSearchPACS struct {
	*fakePACS
	uids []string

	mu        sync.Mutex
	conns     map[net.Conn]int // queries received per association
	busy, top int              // queries in progress, and the most at once
}

// newSeriesSearchPACS serves n studies of two series each. onFind, if not
// nil, is the fakePACS hook, also told how many queries this association has
// carried, counting this one.
func newSeriesSearchPACS(t *testing.T, n int, maxAssoc int32,
	onFind func(uid string, conn net.Conn, nth int) error) (*seriesSearchPACS, *DicomClient) {

	t.Helper()
	p := &seriesSearchPACS{fakePACS: newFakePACSSeries(t, n, 2, 0, maxAssoc, nil), conns: map[net.Conn]int{}}
	p.uids = p.studyUIDs()
	for _, uid := range p.uids {
		p.series[uid][0].desc = "Localizer"
		p.series[uid][1].desc = "Series of " + uid
	}
	p.onFind = func(uid string, conn net.Conn) error {
		p.mu.Lock()
		p.conns[conn]++
		nth := p.conns[conn]
		p.busy++
		p.top = max(p.top, p.busy)
		p.mu.Unlock()
		defer func() { p.mu.Lock(); p.busy--; p.mu.Unlock() }()
		if onFind != nil {
			return onFind(uid, conn, nth)
		}
		time.Sleep(5 * time.Millisecond) // long enough to overlap
		return nil
	}
	host, port := p.addr()
	return p, NewDicomClient(ServerProfile{Host: host, Port: port, RemoteAETitle: "FAKEPACS"}, "TESTSCU")
}

// list runs listSeriesOfStudies, failing if it hangs, if a study is not
// reported exactly once, or if one is reported with another study's series.
// It returns each study's error.
func (p *seriesSearchPACS) list(t *testing.T, ctx context.Context, cl *DicomClient, limit int,
	after func(reported int)) []error {

	t.Helper()
	errs := make([]error, len(p.uids))
	reports := make([]int, len(p.uids))
	total := 0
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		cl.listSeriesOfStudies(ctx, p.uids, limit, func(i int, series []FindResult, err error) {
			reports[i]++
			errs[i] = err
			if err == nil && (len(series) != 2 || series[1].SeriesDescription != "Series of "+p.uids[i]) {
				t.Errorf("study %d: series %v", i, series)
			}
			total++
			if after != nil {
				after(total)
			}
		})
	}()
	select {
	case <-finished:
	case <-time.After(20 * time.Second):
		t.Fatal("the series search hung")
	}
	for i, n := range reports {
		if n != 1 {
			t.Errorf("study %d reported %d times", i, n)
		}
	}
	return errs
}

func (p *seriesSearchPACS) associations() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.conns)
}

func requireNoErrors(t *testing.T, errs []error) {
	t.Helper()
	for i, err := range errs {
		if err != nil {
			t.Errorf("study %d: %v", i, err)
		}
	}
}

// At one association, every study is asked about over the same one.
func TestListSeriesOfStudiesOverOneAssociation(t *testing.T) {
	p, cl := newSeriesSearchPACS(t, 20, 0, nil)
	requireNoErrors(t, p.list(t, context.Background(), cl, 1, nil))
	if n := p.associations(); n != 1 {
		t.Errorf("%d associations for 20 studies, want 1", n)
	}
}

func TestListSeriesOfStudiesInParallel(t *testing.T) {
	p, cl := newSeriesSearchPACS(t, 40, 0, nil)
	requireNoErrors(t, p.list(t, context.Background(), cl, 3, nil))
	if p.top < 2 || p.top > 3 {
		t.Errorf("up to %d queries at once, want 2 or 3", p.top)
	}
	if n, want := p.associations(), len(seriesSearchTargets(40, 3)); n != want {
		t.Errorf("%d associations, want %d, one per group", n, want)
	}
}

// A server that allows one association refuses the others: the search drops to
// one, and still lists every study, once.
func TestListSeriesOfStudiesDegrades(t *testing.T) {
	// Slow enough that a group outlasts the moment the fake PACS gives a
	// released association to close before it counts one too many.
	p, cl := newSeriesSearchPACS(t, 32, 1, func(string, net.Conn, int) error {
		time.Sleep(25 * time.Millisecond)
		return nil
	})
	requireNoErrors(t, p.list(t, context.Background(), cl, 4, nil))
	if p.refused.Load() == 0 {
		t.Error("the server refused nothing; the test did not exercise the fallback")
	}
}

// A server may close an association after a number of requests; the search
// carries on over another.
func TestListSeriesOfStudiesReopensAssociation(t *testing.T) {
	for _, limit := range []int{1, 3} {
		p, cl := newSeriesSearchPACS(t, 30, 0, func(_ string, conn net.Conn, nth int) error {
			if nth > 4 {
				conn.Close()
			}
			return nil
		})
		requireNoErrors(t, p.list(t, context.Background(), cl, limit, nil))
		if n := p.associations(); n < 7 {
			t.Errorf("limit %d: %d associations for 30 studies at 4 each", limit, n)
		}
	}
}

// A study the server will not list is that study's failure alone.
func TestListSeriesOfStudiesOneRefused(t *testing.T) {
	var refuse string
	p, cl := newSeriesSearchPACS(t, 10, 0, func(uid string, _ net.Conn, _ int) error {
		if uid == refuse {
			return errors.New("out of resources")
		}
		return nil
	})
	refuse = p.uids[3]
	for i, err := range p.list(t, context.Background(), cl, 1, nil) {
		var status *netdicom.CFindStatusError
		if refused := errors.As(err, &status); refused != (i == 3) {
			t.Errorf("study %d: %v", i, err)
		}
	}
	if n := p.associations(); n != 1 {
		t.Errorf("%d associations, want 1: a refused query leaves its association usable", n)
	}
}

// A server that stops answering ends the search, rather than being waited out
// once for every study left.
func TestListSeriesOfStudiesSilentServer(t *testing.T) {
	withQueryIdleTimeout(t, 300*time.Millisecond)
	for _, limit := range []int{1, 3} {
		release := make(chan struct{})
		var asked atomic.Int32
		p, cl := newSeriesSearchPACS(t, 30, 0, func(string, net.Conn, int) error {
			if asked.Add(1) > 5 {
				<-release
			}
			return nil
		})
		start := time.Now()
		errs := p.list(t, context.Background(), cl, limit, nil)
		close(release)
		if el := time.Since(start); el > 3*time.Second {
			t.Errorf("limit %d: took %v to give up", limit, el)
		}
		listed, silent := 0, 0
		for i, err := range errs {
			var nr errNoResponse
			switch {
			case err == nil:
				listed++
			case errors.As(err, &nr):
				silent++
			default:
				t.Errorf("limit %d, study %d: %v", limit, i, err)
			}
		}
		if listed != 5 || silent != 25 {
			t.Errorf("limit %d: %d listed and %d unanswered, want 5 and 25", limit, listed, silent)
		}
	}
}

func TestListSeriesOfStudiesCancel(t *testing.T) {
	for _, limit := range []int{1, 3} {
		p, cl := newSeriesSearchPACS(t, 60, 0, nil)
		ctx, cancel := context.WithCancel(context.Background())
		errs := p.list(t, ctx, cl, limit, func(reported int) {
			if reported == 6 {
				cancel()
			}
		})
		listed := 0
		for i, err := range errs {
			switch {
			case err == nil:
				listed++
			case !errors.Is(err, context.Canceled):
				t.Errorf("limit %d, study %d: %v, want cancelled", limit, i, err)
			}
		}
		if listed < 6 || listed > 12 {
			t.Errorf("limit %d: %d studies listed after cancelling at 6", limit, listed)
		}
	}
}

func TestListSeriesOfStudiesNoServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close() // nothing listens there now
	cl := NewDicomClient(ServerProfile{Host: "127.0.0.1", Port: port, RemoteAETitle: "GONE"}, "TESTSCU")
	p := &seriesSearchPACS{}
	for i := range 30 {
		p.uids = append(p.uids, fmt.Sprintf("1.2.%d", i))
	}
	for i, err := range p.list(t, context.Background(), cl, 3, nil) {
		if err == nil {
			t.Errorf("study %d listed by a server that is not there", i)
		}
	}
}

// End to end: the search over a real association.
func TestSearchSeriesAgainstFakePACS(t *testing.T) {
	p, cl := newSeriesSearchPACS(t, 12, 0, nil)
	p.series[p.uids[2]][0].desc = "Sag T1 MPRAGE"
	p.series[p.uids[9]][1].desc = "t1_mprage_iso"
	var studies []FindResult
	for _, uid := range p.uids {
		studies = append(studies, FindResult{StudyInstanceUID: uid})
	}
	list := func(ctx context.Context, uids []string, done func(int, []FindResult, error)) {
		cl.listSeriesOfStudies(ctx, uids, 2, done)
	}
	kept, found := searchSeries(context.Background(), list, studies, newDescriptionFilter("mprage"), nil)
	if len(kept) != 2 || kept[0].StudyInstanceUID != p.uids[2] || kept[1].StudyInstanceUID != p.uids[9] {
		t.Errorf("kept %v, want studies 3 and 10", kept)
	}
	if found.unchecked != 0 || len(found.series[p.uids[2]]) != 2 {
		t.Errorf("unchecked %d, series of study 3 %v; want 0 and both series", found.unchecked, found.series[p.uids[2]])
	}
}

// The rows a search was for stay marked in the tree until the next one.
func TestSeriesFilterMarksSeriesRows(t *testing.T) {
	m := filterTestModel()
	m.seriesFilter = newDescriptionFilter("mprage")
	for id, want := range map[string]bool{
		"R:R1b": true, "R:R1a": false, "S:S3": false, "S:S1": false, "P:P1": false,
	} {
		if got := m.highlighted(id); got != want {
			t.Errorf("highlighted(%s) = %v, want %v", id, got, want)
		}
	}
	if got := len(m.childUIDs("P:P1")); got != 3 {
		t.Errorf("%d studies shown, want 3: the search marks rows, it hides none", got)
	}
	m.clear()
	m.addStudy("DOE^JANE", "P1", "S1", "20240101", "MR BRAIN", "", "MR")
	m.addSeries("S1", "R1b", "MR", "2", "Sag T1 MPRAGE", 176)
	if m.highlighted("R:R1b") {
		t.Error("a row is still marked after the results were cleared")
	}
}
