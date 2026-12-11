package main

import (
	"fmt"
	"strings"
	"unicode"
)

// descriptionFilter is the PACS Query panel's Study Description filter: the
// text to look for, ready for matching, or "" for no filter.
//
// It is applied here, to the studies a query returned, and never sent to the
// server. DICOM wildcard matching is case-sensitive for every text VR but PN
// (PS3.4 C.2.2.2.4), so a conforming server asked for *chest* leaves out
// "CT CHEST" and nothing in its answer says so; and Study Description is an
// optional key (PS3.4 Table C.6-5), which a server may ignore altogether.
type descriptionFilter string

// newDescriptionFilter reads the filter as typed. Spaces and asterisks around
// it are dropped: the match is already anywhere in the description, and the
// panel's other fields teach people to type *chest*.
func newDescriptionFilter(text string) descriptionFilter {
	return descriptionFilter(strings.ToLower(strings.TrimFunc(text, func(r rune) bool {
		return r == '*' || unicode.IsSpace(r)
	})))
}

// apply returns the studies whose description contains the filter, in the
// order given, and counts what it saw. With no filter it keeps every study.
func (f descriptionFilter) apply(results []FindResult) ([]FindResult, studyCounts) {
	counts := studyCounts{filtered: f != "", received: len(results)}
	var kept []FindResult
	for _, r := range results {
		if strings.TrimSpace(r.StudyDescription) != "" {
			counts.described++
		}
		if strings.Contains(strings.ToLower(r.StudyDescription), string(f)) {
			kept = append(kept, r)
		}
	}
	counts.matched = len(kept)
	return kept, counts
}

// unconstrainedWarning is the confirmation shown before a query that nothing
// limits. A description alone does not count as a limit, since the server
// never sees it; the wording says so, as the user did fill something in.
func (f descriptionFilter) unconstrainedWarning() string {
	if f == "" {
		return "No search parameters have been specified.\n\n" +
			"Running an unconstrained query may retrieve a large number of results and place unnecessary load on the PACS server.\n\n" +
			"Do you want to proceed?"
	}
	return "The study description does not limit what the PACS sends: dicomqr applies it once the results arrive.\n\n" +
		"With no other search parameter, the query may retrieve a large number of results and place unnecessary load on the PACS server.\n\n" +
		"Do you want to proceed?"
}

// studyCounts is how many studies a query returned and, when a description
// filter was set, how many of them matched.
type studyCounts struct {
	filtered  bool // a description filter was set
	received  int  // studies the server returned
	described int  // of those, how many have a description at all
	matched   int  // of those, how many the filter kept
}

// String words the counts for the status bar. A filter that hid everything
// because the server sent no descriptions says so: "0 of 340 studies match"
// would read as there being no such study.
func (c studyCounts) String() string {
	studies := plural(c.received, "study", "studies")
	switch {
	case !c.filtered || c.received == 0:
		return studies
	case c.described == 0:
		return fmt.Sprintf("no match among %s: the server sent no study descriptions", studies)
	case c.matched == 1:
		return fmt.Sprintf("1 of %s matches", studies)
	}
	return fmt.Sprintf("%d of %s match", c.matched, studies)
}
