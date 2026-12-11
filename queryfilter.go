package main

import (
	"fmt"
	"strings"
	"unicode"
)

// descriptionFilter is what the PACS Query panel's Study Description or Series
// Description field asks for: the text to look for, ready for matching, or ""
// for no filter.
//
// It is applied here, to what a query returned, and never sent to the server.
// DICOM wildcard matching is case-sensitive for every text VR but PN (PS3.4
// C.2.2.2.4), so a conforming server asked for *chest* leaves out "CT CHEST"
// and nothing in its answer says so; and both descriptions are optional keys
// (PS3.4 C.6.2.1), which a server may ignore altogether.
type descriptionFilter string

// newDescriptionFilter reads the filter as typed. Spaces and asterisks around
// it are dropped: the match is already anywhere in the description, and the
// panel's other fields teach people to type *chest*.
func newDescriptionFilter(text string) descriptionFilter {
	return descriptionFilter(strings.ToLower(strings.TrimFunc(text, func(r rune) bool {
		return r == '*' || unicode.IsSpace(r)
	})))
}

// matches reports whether description contains the filter's text. With no
// filter everything matches.
func (f descriptionFilter) matches(description string) bool {
	return strings.Contains(strings.ToLower(description), string(f))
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
		if f.matches(r.StudyDescription) {
			kept = append(kept, r)
		}
	}
	counts.matched = len(kept)
	return kept, counts
}

// unconstrainedQueryWarning is the confirmation shown before a query that
// nothing limits. A description alone does not count as a limit, since the
// server never sees it; described says one was filled in, so the wording can
// say why it is being asked anyway.
func unconstrainedQueryWarning(described bool) string {
	if !described {
		return "No search parameters have been specified.\n\n" +
			"Running an unconstrained query may retrieve a large number of results and place unnecessary load on the PACS server.\n\n" +
			"Do you want to proceed?"
	}
	return "A description does not limit what the PACS sends: dicomqr applies it once the results arrive.\n\n" +
		"With no other search parameter, the query may retrieve a large number of results and place unnecessary load on the PACS server.\n\n" +
		"Do you want to proceed?"
}

// studyCounts is how many studies a query returned and, when it looked for a
// description, how many of them matched.
type studyCounts struct {
	filtered    bool // a study description was looked for
	received    int  // studies the server returned
	described   int  // of those, how many have a description at all
	searched    bool // a series description was looked for (seriessearch.go)
	unchecked   int  // studies whose series could not be listed
	seriesBlank bool // series were listed, but none had a description
	matched     int  // studies kept in the end
}

// withSeries adds the outcome of a series search that kept matched studies.
func (c studyCounts) withSeries(matched int, s seriesSearch) studyCounts {
	c.searched = true
	c.unchecked = s.unchecked
	c.seriesBlank = s.blank
	c.matched = matched
	return c
}

// String words the counts for the status bar. A search that found nothing
// because the server sent no descriptions says so: "0 of 340 studies match"
// would read as there being no such study.
func (c studyCounts) String() string {
	studies := plural(c.received, "study", "studies")
	if c.received == 0 || !c.filtered && !c.searched {
		return studies
	}
	if c.filtered && c.described == 0 {
		return fmt.Sprintf("no match among %s: the server sent no study descriptions", studies)
	}
	var text string
	switch {
	case c.seriesBlank:
		text = fmt.Sprintf("no match among %s: the server sent no series descriptions", studies)
	case c.matched == 1:
		text = fmt.Sprintf("1 of %s matches", studies)
	default:
		text = fmt.Sprintf("%d of %s match", c.matched, studies)
	}
	if c.unchecked > 0 {
		text += fmt.Sprintf(", %d not checked", c.unchecked)
	}
	return text
}

// queryStatus is the status line of a finished query. studyErr is what cut its
// list of studies short, if anything did; series is its series search, if it
// made one, and stopped says the user cancelled that.
func queryStatus(c studyCounts, studyErr error, series seriesSearch, stopped bool) string {
	switch {
	case stopped && c.unchecked > 0:
		return fmt.Sprintf("Query cancelled — %s", c)
	case studyErr != nil:
		return fmt.Sprintf("Query incomplete — %s, then: %v", c, studyErr)
	case c.unchecked > 0:
		return fmt.Sprintf("Query incomplete — %s: %v", c, series.err)
	}
	return fmt.Sprintf("Query complete — %s", c)
}
