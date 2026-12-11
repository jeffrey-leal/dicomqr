package main

// Finding studies by the description of a series in them (user decision
// 2026-12-11). A STUDY-level query cannot ask for it: Series Description
// belongs to the SERIES level, and a standard C-FIND lists the series of one
// study at a time. So the search asks for the series of each study the study
// query found — the request expanding its row makes — and keeps the studies
// with a series whose description contains the text (descriptionFilter: any
// part of it, in any case).
//
// A relational query, one SERIES-level C-FIND over every study, would be a
// single request, but it is an optional extension a server has to negotiate,
// and wildcard matching is case-sensitive besides (queryfilter.go).

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	netdicom "github.com/algm/go-netdicom"
)

// seriesSearchConfirmAbove is how many studies a series search covers without
// asking first: each one is a request of its own to the server.
const seriesSearchConfirmAbove = 100

// seriesSearchConfirmText is that question.
func seriesSearchConfirmText(studies int) string {
	return fmt.Sprintf("The search found %d studies. Looking for a series description means asking the PACS "+
		"for the series of each one, %d requests.\n\n"+
		"A date range, a modality or a study description makes the search smaller.\n\n"+
		"Do you want to proceed?", studies, studies)
}

// studySeriesLister lists the series of each study in uids, calling done once
// for every one of them, one call at a time, with its series or why they could
// not be listed. DicomClient.listSeriesOfStudies is the real one.
type studySeriesLister func(ctx context.Context, uids []string, done func(i int, series []FindResult, err error))

// seriesSearch is what looking for a series description found.
type seriesSearch struct {
	// series is every series of each study that matched, by study UID.
	series map[string][]FindResult
	// unchecked is how many studies could not be checked — their series list
	// failed, or the search was stopped first — and err is why the first was.
	unchecked int
	err       error
	// blank is set when series were listed but not one had a description.
	blank bool
}

// searchSeries keeps the studies with a series whose description f matches, in
// the order given. progress, if not nil, hears the running totals after each
// study.
func searchSeries(ctx context.Context, list studySeriesLister, studies []FindResult, f descriptionFilter,
	progress func(done, matched int)) ([]FindResult, seriesSearch) {

	uids := make([]string, len(studies))
	for i, s := range studies {
		uids[i] = s.StudyInstanceUID
	}
	found := seriesSearch{series: make(map[string][]FindResult)}
	done, listed, described := 0, 0, 0
	list(ctx, uids, func(i int, series []FindResult, err error) {
		done++
		if progress != nil {
			defer func() { progress(done, len(found.series)) }()
		}
		if err != nil {
			found.unchecked++
			if found.err == nil {
				found.err = err
			}
			return
		}
		matched := false
		for _, s := range series {
			listed++
			if strings.TrimSpace(s.SeriesDescription) != "" {
				described++
			}
			matched = matched || f.matches(s.SeriesDescription)
		}
		if matched {
			found.series[uids[i]] = series
		}
	})
	found.blank = listed > 0 && described == 0

	var kept []FindResult
	for _, s := range studies {
		if _, ok := found.series[s.StudyInstanceUID]; ok {
			kept = append(kept, s)
		}
	}
	return kept, found
}

// seriesSearchMinTarget and seriesSearchTargetsPerAssociation size the groups
// of studies a search is split into, as pushMinTargetFiles and
// pushTargetsPerAssociation do for a push: each group opens an association of
// its own, and a few groups per association keep one slow study from leaving
// the others idle.
const (
	seriesSearchMinTarget             = 8
	seriesSearchTargetsPerAssociation = 2
)

// seriesSearchTargets splits n studies into those groups. With one association
// allowed it is a single group.
func seriesSearchTargets(n, limit int) [][]int {
	all := make([]int, n)
	for i := range all {
		all[i] = i
	}
	if n == 0 {
		return nil
	}
	if limit <= 1 {
		return [][]int{all}
	}
	groups := limit * seriesSearchTargetsPerAssociation
	return slices.Collect(slices.Chunk(all, max(seriesSearchMinTarget, (n+groups-1)/groups)))
}

// listSeriesOfStudies lists the series of each study in uids, over up to limit
// associations at once, each carrying one study's query after another — a
// handshake per study was most of the cost (measured on DICOMSRV, 19 studies:
// 207 ms, against 81 on one association and 54 over four).
//
// It runs on the retrieve's scheduler (retrievesched.go) and takes its
// fallback with it: an association that fails while several are allowed drops
// the search to one, and its group is run again for the studies it had not
// done. A failure at one association, on an association that listed nothing,
// ends the search — the server has stopped serving, and every study left would
// only wait out the same timeout. A study the server answers with a failure
// status is that study's failure alone.
func (c *DicomClient) listSeriesOfStudies(ctx context.Context, uids []string, limit int,
	done func(i int, series []FindResult, err error)) {

	var mu sync.Mutex
	report := func(i int, series []FindResult, err error) {
		mu.Lock()
		defer mu.Unlock()
		done(i, series, err)
	}

	runCtx, giveUp := context.WithCancelCause(ctx)
	defer giveUp(nil)
	pending := seriesSearchTargets(len(uids), limit)
	sched := newRetrieveRun(len(pending), limit)
	sched.onDegrade = func(err error) {
		logWarn("query: listing series over several associations failed (%v) — continuing over one", err)
	}
	sched.run(runCtx, func(tctx context.Context, t int) error {
		parallel := sched.beganParallel(t)
		rest, err := c.listSeriesGroup(tctx, uids, pending[t], report)
		pending[t] = rest
		if err != nil && !parallel {
			giveUp(err)
		}
		return err
	})

	for t, r := range sched.outcome() {
		err := r.err
		if cause := context.Cause(runCtx); cause != nil {
			err = cause
		}
		for _, i := range pending[t] {
			report(i, nil, err)
		}
	}
}

// listSeriesGroup lists the studies uids[i] for each i in group, reporting
// each, and returns those it did not get to and why. An association that fails
// after listing something is replaced and the group carries on: a server is
// free to close one after so many requests. One that fails without listing
// anything ends the group.
func (c *DicomClient) listSeriesGroup(ctx context.Context, uids []string, group []int,
	report func(i int, series []FindResult, err error)) (rest []int, err error) {

	for rest = group; len(rest) > 0; {
		n, err := c.listSeriesOnce(ctx, uids, rest, report)
		rest = rest[n:]
		switch {
		case ctx.Err() != nil:
			return rest, ctx.Err()
		case err != nil && n == 0:
			return rest, err
		}
	}
	return nil, nil
}

// listSeriesOnce lists as much of group as one association will, returning how
// many studies that was and, if it stopped short, why.
func (c *DicomClient) listSeriesOnce(ctx context.Context, uids []string, group []int,
	report func(i int, series []FindResult, err error)) (n int, err error) {

	s, err := c.openFind(ctx, "c-find")
	if err != nil {
		return 0, err
	}
	// Waited for, unlike a lone query's: the group's next association opens
	// straight after this one, and must not be counted on top of it.
	defer s.closeAndWait()

	for n, i := range group {
		var series []FindResult
		err := s.find(netdicom.QRLevelSeries,
			buildFindFilter("SERIES", map[string]string{"StudyInstanceUID": uids[i]}),
			func(r FindResult) bool {
				series = append(series, r)
				return ctx.Err() == nil
			})
		if err == nil {
			err = ctx.Err() // a cancelled query can end without an error of its own
		}
		var refused *netdicom.CFindStatusError
		switch {
		case errors.As(err, &refused):
			logWarn("query: could not list the series of study %s: %v", uids[i], err)
			report(i, nil, err)
		case err != nil:
			return n, err
		default:
			report(i, series, nil)
		}
	}
	return len(group), nil
}
