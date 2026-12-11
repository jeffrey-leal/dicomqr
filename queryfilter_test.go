package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/grailbio/go-dicom/dicomtag"
)

func TestDescriptionFilterMatching(t *testing.T) {
	cases := []struct {
		filter, description string
		want                bool
	}{
		// Any case on either side, anywhere in the description.
		{"chest", "CT CHEST W/O CONTRAST", true},
		{"CHEST", "ct chest w/o contrast", true},
		{"ChEsT", "Chest", true},
		{"ct", "CT CHEST", true},
		{"contrast", "CT CHEST W/O CONTRAST", true},
		{"hes", "CT CHEST", true},
		{"chest w/o", "CT CHEST W/O CONTRAST", true},
		{"abdomen", "CT CHEST", false},
		{"chest abdomen", "CT CHEST AND ABDOMEN", false}, // one substring, not separate words

		// Spaces and asterisks around the text are not part of it.
		{"  chest ", "CT CHEST", true},
		{"*chest*", "CT CHEST", true},
		{" * chest * ", "CT CHEST", true},
		{"chest*", "CHEST", true},
		{"t2*", "MR T2* GRE", true},

		// Within it they are, and stand for themselves.
		{"ct*chest", "CT AND CHEST", false},
		{"t2* gre", "MR T2* GRE", true},

		// Letters outside ASCII.
		{"schädel", "MR SCHÄDEL", true},
		{"ÉPAULE", "irm épaule droite", true},

		// No filter keeps everything; a filter never matches nothing.
		{"", "CT CHEST", true},
		{"", "", true},
		{"   ", "CT CHEST", true},
		{"*", "", true},
		{"chest", "", false},
		{"chest", "   ", false},
	}
	for _, c := range cases {
		kept, _ := newDescriptionFilter(c.filter).apply([]FindResult{{StudyDescription: c.description}})
		if got := len(kept) == 1; got != c.want {
			t.Errorf("filter %q on %q: matched %v, want %v", c.filter, c.description, got, c.want)
		}
	}
}

func TestDescriptionFilterKeepsOrderAndCounts(t *testing.T) {
	results := []FindResult{
		{StudyInstanceUID: "1", StudyDescription: "CT CHEST"},
		{StudyInstanceUID: "2", StudyDescription: "MR BRAIN"},
		{StudyInstanceUID: "3", StudyDescription: ""},
		{StudyInstanceUID: "4", StudyDescription: "Chest 2 views"},
	}
	kept, counts := newDescriptionFilter("chest").apply(results)
	var uids []string
	for _, r := range kept {
		uids = append(uids, r.StudyInstanceUID)
	}
	if got := strings.Join(uids, ","); got != "1,4" {
		t.Errorf("kept %s, want 1,4", got)
	}
	if want := (studyCounts{filtered: true, received: 4, described: 3, matched: 2}); counts != want {
		t.Errorf("counts %+v, want %+v", counts, want)
	}

	kept, counts = newDescriptionFilter(" * ").apply(results)
	if len(kept) != 4 || counts.filtered {
		t.Errorf("a blank filter kept %d of 4 studies, filtered=%v; want all, false", len(kept), counts.filtered)
	}
}

func TestStudyCountsWording(t *testing.T) {
	cases := []struct {
		counts studyCounts
		want   string
	}{
		{studyCounts{received: 340, described: 300, matched: 340}, "340 studies"},
		{studyCounts{received: 1, described: 1, matched: 1}, "1 study"},
		{studyCounts{filtered: true, received: 340, described: 300, matched: 12}, "12 of 340 studies match"},
		{studyCounts{filtered: true, received: 340, described: 300, matched: 1}, "1 of 340 studies matches"},
		{studyCounts{filtered: true, received: 340, described: 300}, "0 of 340 studies match"},
		// The filter hid everything because there was nothing to match.
		{studyCounts{filtered: true, received: 340}, "no match among 340 studies: the server sent no study descriptions"},
		// Nothing came back at all, which is not the filter's doing.
		{studyCounts{filtered: true}, "0 studies"},
		// Nor is an unfiltered query reported as missing descriptions.
		{studyCounts{received: 340, matched: 340}, "340 studies"},
	}
	for _, c := range cases {
		if got := c.counts.String(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.counts, got, c.want)
		}
	}
}

func TestStudyCountsWithSeries(t *testing.T) {
	base := studyCounts{received: 340, described: 300, matched: 40}
	desc := base
	desc.filtered = true
	cases := []struct {
		name    string
		counts  studyCounts
		matched int
		search  seriesSearch
		want    string
	}{
		{"series only", base, 12, seriesSearch{}, "12 of 340 studies match"},
		{"both fields", desc, 1, seriesSearch{}, "1 of 340 studies matches"},
		{"some not checked", base, 12, seriesSearch{unchecked: 3}, "12 of 340 studies match, 3 not checked"},
		{"no descriptions sent", base, 0, seriesSearch{blank: true},
			"no match among 340 studies: the server sent no series descriptions"},
		{"none sent, some not checked", base, 0, seriesSearch{blank: true, unchecked: 2},
			"no match among 340 studies: the server sent no series descriptions, 2 not checked"},
	}
	for _, c := range cases {
		if got := c.counts.withSeries(c.matched, c.search).String(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestQueryStatus(t *testing.T) {
	studyErr, seriesErr := errors.New("connection lost"), errors.New("refused")
	plain := studyCounts{received: 340, matched: 340}
	whole := plain.withSeries(12, seriesSearch{})
	part := plain.withSeries(12, seriesSearch{unchecked: 3})
	cases := []struct {
		counts   studyCounts
		studyErr error
		series   seriesSearch
		stopped  bool
		want     string
	}{
		{plain, nil, seriesSearch{}, false, "Query complete — 340 studies"},
		{plain, studyErr, seriesSearch{}, false, "Query incomplete — 340 studies, then: connection lost"},
		{whole, nil, seriesSearch{}, false, "Query complete — 12 of 340 studies match"},
		{whole, studyErr, seriesSearch{}, false, "Query incomplete — 12 of 340 studies match, then: connection lost"},
		// Studies left out because their series could not be listed are said.
		{part, nil, seriesSearch{unchecked: 3, err: seriesErr}, false,
			"Query incomplete — 12 of 340 studies match, 3 not checked: refused"},
		{part, nil, seriesSearch{unchecked: 3, err: context.Canceled}, true,
			"Query cancelled — 12 of 340 studies match, 3 not checked"},
		// Cancelled too late to stop anything.
		{whole, nil, seriesSearch{}, true, "Query complete — 12 of 340 studies match"},
	}
	for _, c := range cases {
		if got := queryStatus(c.counts, c.studyErr, c.series, c.stopped); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}

// A description on its own is still an unconstrained query, and the warning
// must not claim nothing was entered.
func TestUnconstrainedQueryWarning(t *testing.T) {
	const none = "No search parameters have been specified"
	if got := unconstrainedQueryWarning(false); !strings.Contains(got, none) {
		t.Errorf("warning with nothing entered: %q", got)
	}
	if got := unconstrainedQueryWarning(true); strings.Contains(got, none) || !strings.Contains(got, "does not limit what the PACS sends") {
		t.Errorf("warning with a description: %q", got)
	}
}

// The description goes to the server only as a return key. Sent as a match it
// would be case-sensitive, and silently lose studies the filter should keep.
func TestStudyQueryNeverMatchesOnDescription(t *testing.T) {
	elems := buildFindFilter("STUDY", map[string]string{"StudyDescription": "*chest*"})
	for _, e := range elems {
		if e.Tag == dicomtag.StudyDescription {
			if s, err := e.GetString(); err != nil || s != "" {
				t.Errorf("Study Description sent as %q (%v), want an empty return key", s, err)
			}
			return
		}
	}
	t.Error("the query does not ask for Study Description, which the filter needs")
}
