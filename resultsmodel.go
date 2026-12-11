package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// node kinds
const (
	kindPatient = "P"
	kindStudy   = "S"
	kindSeries  = "R"
	kindImage   = "I"
)

// resultNode is one node in the query results tree.
type resultNode struct {
	id       string
	kind     string
	label    string
	children []string
	sortKey  string // patient: lower-case name; study: YYYYMMDD date; series: zero-padded number

	// DICOM identifiers used when building C-MOVE query datasets
	patientID         string
	studyInstanceUID  string
	seriesInstanceUID string
	sopInstanceUID    string

	seriesLoaded bool   // true once a series C-FIND has been fired for this study node
	counted      bool   // study nodes: setStudyCounts has added the size to label
	parentID     string // empty for patient nodes; patID for study nodes; sID for series nodes

	// Raw DICOM field values retained to derive the local download folder
	// for a node (localFolderFor).
	patientName  string // patient nodes
	studyDate    string // study nodes
	studyDesc    string // study nodes
	seriesNumber string // series nodes
	seriesDesc   string // series nodes
	modality     string // series nodes
}

// resultsModel is the data model backing the Fyne widget.Tree for query results.
type resultsModel struct {
	nodes    map[string]*resultNode
	roots    []string
	filter   string
	filtered []string // root-level IDs that survive the filter
	// filteredStudies is each surviving patient's studies that do, while a
	// filter is set.
	filteredStudies map[string][]string
	// seriesFilter is the series description the query that filled the model
	// looked for; the series it matches are highlighted.
	seriesFilter descriptionFilter
}

func newResultsModel() *resultsModel {
	return &resultsModel{nodes: make(map[string]*resultNode)}
}

// sortedInsert uses binary search to find the correct position for id in list
// and inserts it there. list is assumed to be already sorted by sortKey.
func (m *resultsModel) sortedInsert(list *[]string, id string) {
	pos := sort.Search(len(*list), func(i int) bool {
		return m.nodes[(*list)[i]].sortKey >= m.nodes[id].sortKey
	})
	// In place: the old append-of-an-append copied the whole tail into a new
	// slice on every insert, so building a large tree allocated quadratically.
	*list = slices.Insert(*list, pos, id)
}

func (m *resultsModel) clear() {
	m.nodes = make(map[string]*resultNode)
	m.roots = nil
	m.filtered = nil
	m.filteredStudies = nil
	m.seriesFilter = ""
}

// addStudy inserts a study node (and its parent patient node if needed).
func (m *resultsModel) addStudy(patientName, patientID, studyUID, studyDate, studyDesc, accession, modalities string) {
	patID := "P:" + patientID
	if _, ok := m.nodes[patID]; !ok {
		label := fmt.Sprintf("Patient: %s", patientName)
		if patientID != "" {
			label += fmt.Sprintf("  (ID: %s)", patientID)
		}
		m.nodes[patID] = &resultNode{
			id: patID, kind: kindPatient, label: label,
			patientID:   patientID,
			patientName: patientName,
			sortKey:     strings.ToLower(patientName),
		}
		m.sortedInsert(&m.roots, patID)
	}

	sID := "S:" + studyUID
	if _, ok := m.nodes[sID]; !ok {
		label := fmt.Sprintf("Study: %s", studyDate)
		if studyDesc != "" {
			label += "  " + studyDesc
		}
		if accession != "" {
			label += fmt.Sprintf("  ACC: %s", accession)
		}
		if modalities != "" {
			label += fmt.Sprintf("  [%s]", modalities)
		}
		m.nodes[sID] = &resultNode{
			id: sID, kind: kindStudy, label: label,
			patientID: patientID, studyInstanceUID: studyUID,
			sortKey:   studyDate,
			parentID:  patID,
			studyDate: studyDate,
			studyDesc: studyDesc,
		}
		parent := m.nodes[patID]
		m.sortedInsert(&parent.children, sID)
	}
}

// setStudyCounts adds the study's size, as a STUDY-level query reported it, to
// its row — "(3 series, 412 images)" — so a retrieve can be judged before it is
// started. A count the server did not report (0) is left out, and a study
// whose server reported neither is unchanged. Only the query results call
// this: Local Browse and Import label studies from files already on disk.
func (m *resultsModel) setStudyCounts(studyUID string, series, instances int) {
	n, ok := m.nodes["S:"+studyUID]
	if !ok || n.counted {
		return
	}
	var parts []string
	if series > 0 {
		parts = append(parts, plural(series, "series", "series"))
	}
	if instances > 0 {
		parts = append(parts, plural(instances, "image", "images"))
	}
	if len(parts) == 0 {
		return
	}
	n.label += "  (" + strings.Join(parts, ", ") + ")"
	n.counted = true
}

// addSeries inserts a series node under an existing study node.
func (m *resultsModel) addSeries(studyUID, seriesUID, modality, seriesNumber, seriesDesc string, numInstances int) {
	sID := "S:" + studyUID
	rID := "R:" + seriesUID
	if _, ok := m.nodes[rID]; !ok {
		label := fmt.Sprintf("Series %s: %s", seriesNumber, modality)
		if seriesDesc != "" {
			label += "  " + seriesDesc
		}
		if numInstances > 0 {
			label += fmt.Sprintf("  [%d images]", numInstances)
		}
		study, ok := m.nodes[sID]
		if !ok {
			return
		}
		n, _ := strconv.Atoi(strings.TrimSpace(seriesNumber))
		m.nodes[rID] = &resultNode{
			id: rID, kind: kindSeries, label: label,
			patientID:         study.patientID, // propagate so retrieve can build C-MOVE filters
			studyInstanceUID:  studyUID,
			seriesInstanceUID: seriesUID,
			sortKey:           fmt.Sprintf("%010d", n),
			parentID:          sID,
			seriesNumber:      seriesNumber,
			seriesDesc:        seriesDesc,
			modality:          modality,
		}
		m.sortedInsert(&study.children, rID)
	}
}

// modalityFor returns the modality of a series node ("" for other kinds).
func (m *resultsModel) modalityFor(id string) string {
	if n, ok := m.nodes[id]; ok {
		return n.modality
	}
	return ""
}

func (m *resultsModel) parentOf(id string) string {
	if n, ok := m.nodes[id]; ok {
		return n.parentID
	}
	return ""
}

func (m *resultsModel) isSeriesLoaded(id string) bool {
	n, ok := m.nodes[id]
	return ok && n.seriesLoaded
}

func (m *resultsModel) markSeriesLoaded(id string) {
	if n, ok := m.nodes[id]; ok {
		n.seriesLoaded = true
	}
}

// unmarkSeriesLoaded undoes markSeriesLoaded after a series query failed, so
// the next time the study is expanded its series are asked for again.
// markSeriesLoaded runs before the query (to stop a second expand firing a
// duplicate), so without this one failed query left the study empty for
// good, with nothing on screen to say why.
func (m *resultsModel) unmarkSeriesLoaded(id string) {
	if n, ok := m.nodes[id]; ok {
		n.seriesLoaded = false
	}
}

// setFilter stores a filter string and recomputes the visible rows.
func (m *resultsModel) setFilter(f string) {
	m.filter = strings.ToLower(strings.TrimSpace(f))
	m.applyFilter()
}

// applyFilter recomputes which patients and studies the filter shows. A study
// is shown when its own row matches or any of its series does, and always with
// all of its series — what is on screen is then the whole study, which is what
// selecting it acts on. A patient whose own row matches keeps every study.
func (m *resultsModel) applyFilter() {
	m.filtered, m.filteredStudies = nil, nil
	if m.filter == "" {
		return
	}
	m.filteredStudies = make(map[string][]string)
	for _, id := range m.roots {
		studies := m.nodes[id].children
		if !m.labelMatchesFilter(id) {
			var matching []string
			for _, s := range studies {
				if m.nodeMatchesFilter(s) {
					matching = append(matching, s)
				}
			}
			studies = matching
		}
		if len(studies) > 0 {
			m.filtered = append(m.filtered, id)
			m.filteredStudies[id] = studies
		}
	}
}

// labelMatchesFilter reports whether id's own row contains the filter text.
func (m *resultsModel) labelMatchesFilter(id string) bool {
	n, ok := m.nodes[id]
	return ok && m.filter != "" && strings.Contains(strings.ToLower(n.label), m.filter)
}

// highlighted reports whether id's row is one the user is looking for, so the
// tree can mark it: inside a study shown for one of its series, nothing else
// says which.
func (m *resultsModel) highlighted(id string) bool {
	if m.labelMatchesFilter(id) {
		return true
	}
	n, ok := m.nodes[id]
	return ok && n.kind == kindSeries && m.seriesFilter != "" && m.seriesFilter.matches(n.seriesDesc)
}

// shown reports whether id is in the tree and not hidden by the filter. A row
// inside a collapsed branch is shown.
func (m *resultsModel) shown(id string) bool {
	n, ok := m.nodes[id]
	switch {
	case !ok:
		return false
	case m.filter == "":
		return true
	case n.kind == kindPatient:
		return len(m.filteredStudies[id]) > 0
	case n.kind == kindStudy:
		return slices.Contains(m.filteredStudies[n.parentID], id)
	}
	return m.shown(n.parentID)
}

// hiddenNote is the clause a patient's row carries while the filter hides some
// of its studies, or "": everything done to the patient then reaches only the
// studies shown, and the row has to say so.
func (m *resultsModel) hiddenNote(id string) string {
	n, ok := m.nodes[id]
	if !ok || m.filter == "" || n.kind != kindPatient {
		return ""
	}
	if shown := len(m.filteredStudies[id]); shown < len(n.children) {
		return fmt.Sprintf("  (%d of %d studies shown)", shown, len(n.children))
	}
	return ""
}

func (m *resultsModel) nodeMatchesFilter(id string) bool {
	n, ok := m.nodes[id]
	if !ok {
		return false
	}
	if m.labelMatchesFilter(id) {
		return true
	}
	for _, child := range n.children {
		if m.nodeMatchesFilter(child) {
			return true
		}
	}
	return false
}

func (m *resultsModel) activeRoots() []string {
	// When a filter is active, m.filtered is authoritative even when empty
	// (no matches). Keying off m.filtered != nil here would wrongly fall back
	// to showing all roots when a filter matches nothing.
	if m.filter != "" {
		return m.filtered
	}
	return m.roots
}

// --- Fyne widget.Tree interface ---

// childUIDs is the rows beneath id as the filter leaves them. Selection fan-out
// and every action on a branch go through it too, so they reach exactly what
// the tree shows.
func (m *resultsModel) childUIDs(id string) []string {
	if id == "" {
		return m.activeRoots()
	}
	n, ok := m.nodes[id]
	if !ok {
		return nil
	}
	if m.filter != "" && n.kind == kindPatient {
		return m.filteredStudies[id]
	}
	return n.children
}

func (m *resultsModel) isBranch(id string) bool {
	if id == "" {
		// Virtual root must be a branch so Tree.walk recurses into childUIDs("").
		return true
	}
	n, ok := m.nodes[id]
	if !ok {
		return false
	}
	// Patient and study nodes are always branches; study nodes show an expand
	// arrow before series are loaded so OnBranchOpened can trigger lazy loading.
	return n.kind == kindPatient || n.kind == kindStudy
}

func (m *resultsModel) labelFor(id string) string {
	if n, ok := m.nodes[id]; ok {
		return n.label
	}
	return id
}

// uidsForNode returns the DICOM UIDs for a given tree node ID.
func (m *resultsModel) uidsForNode(id string) (patientID, studyUID, seriesUID, sopUID string) {
	n, ok := m.nodes[id]
	if !ok {
		return
	}
	return n.patientID, n.studyInstanceUID, n.seriesInstanceUID, n.sopInstanceUID
}

// localFolderFor returns the best local folder path for a given tree node,
// using the same hierarchy as organizeFilePath. It tries the most-specific
// path first (series → study → patient → downloadDir), returning the first
// that exists on disk, or downloadDir when none do.
func (m *resultsModel) localFolderFor(id, downloadDir string) string {
	if downloadDir == "" {
		return ""
	}
	n, ok := m.nodes[id]
	if !ok {
		return downloadDir
	}

	// Folder name components use the same sanitize/truncate rules as
	// organizeFilePath in storagescp.go (same package, so the helpers are
	// accessible) — patientFolderName/studyFolderName/seriesFolderName.
	var components []string
	switch n.kind {
	case kindSeries:
		study, ok := m.nodes["S:"+n.studyInstanceUID]
		if !ok {
			return downloadDir
		}
		pat, ok := m.nodes["P:"+n.patientID]
		if !ok {
			return downloadDir
		}
		components = []string{
			patientFolderName(pat.patientName, n.patientID),
			studyFolderName(study.studyDesc, study.studyDate),
			seriesFolderName(n.seriesDesc, n.seriesNumber),
		}
	case kindStudy:
		pat, ok := m.nodes["P:"+n.patientID]
		if !ok {
			return downloadDir
		}
		components = []string{
			patientFolderName(pat.patientName, n.patientID),
			studyFolderName(n.studyDesc, n.studyDate),
		}
	case kindPatient:
		components = []string{patientFolderName(n.patientName, n.patientID)}
	default:
		return downloadDir
	}

	// Try the most-specific path first, falling back to broader paths.
	for len(components) > 0 {
		p := filepath.Join(append([]string{downloadDir}, components...)...)
		if _, err := os.Stat(p); err == nil {
			return p
		}
		components = components[:len(components)-1]
	}
	return downloadDir
}
