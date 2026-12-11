package netdicom

// This file implements the ServiceUser (i.e., a DICOM DIMSE client) class.

//go:generate stringer -type QRLevel

import (
	"fmt"
	"net"
	"sort"
	"sync"
	"time"

	"github.com/algm/go-netdicom/commandset"
	"github.com/algm/go-netdicom/dimse"
	"github.com/algm/go-netdicom/pdu"
	"github.com/grailbio/go-dicom"
	"github.com/grailbio/go-dicom/dicomio"
	"github.com/grailbio/go-dicom/dicomlog"
	"github.com/grailbio/go-dicom/dicomtag"
	"github.com/grailbio/go-dicom/dicomuid"
)

type serviceUserStatus int

const (
	serviceUserInitial = iota
	serviceUserAssociationActive
	serviceUserClosed
)

// ServiceUser encapsulates implements the client side of DICOM network protocol.
//
//	user, err := netdicom.NewServiceUser(netdicom.ServiceUserParams{SOPClasses: sopclass.QRFindClasses})
//	// Connect to server 1.2.3.4, port 8888
//	user.Connect("1.2.3.4:8888")
//	// Send test.dcm to the server
//	ds, err := dicom.ReadDataSetFromFile("test.dcm", dicom.ReadOptions{})
//	err := user.CStore(ds)
//	// Disconnect
//	user.Release()
//
// The ServiceUser class is thread compatible. That is, you cannot call C*
// methods - say CStore and CFind requests - concurrently from two goroutines.
// You must wait for CStore to finish before issuing CFind.
type ServiceUser struct {
	label    string // For  logging
	upcallCh chan upcallEvent

	mu   *sync.Mutex
	cond *sync.Cond // Broadcast when status changes.
	disp *serviceDispatcher

	// closed is closed once the association's transport connection has
	// gone (dicomqr local patch), for ReleaseAndWait.
	closed chan struct{}

	// Following fields are guarded by mu.
	status serviceUserStatus
	cm     *contextManager // Set only after the handshake completes.
	// rejected is the peer's A-ASSOCIATE-RJ, if it refused the association
	// (dicomqr local patch); waitUntilReady reports it.
	rejected *pdu.AAssociateRj
	// activeCommands map[uint16]*userCommandState // List of commands running
}

// ServiceUserParams defines parameters for a ServiceUser.
type ServiceUserParams struct {
	// Application-entity title of the peer. If empty, set to "unknown-called-ae"
	CalledAETitle string
	// Application-entity title of the client. If empty, set to
	// "unknown-calling-ae"
	CallingAETitle string

	// List of SOPUIDs wanted by the client. The value is typically one of
	// the constants listed in sopclass package.
	SOPClasses []string

	// List of Transfer syntaxes supported by the user.  If you know the
	// transer syntax of the file you are going to copy, set that here.
	// Otherwise, you'll need to re-encode the data w/ the given transfer
	// syntax yourself.
	//
	// TODO(saito) Support reencoding internally on C_STORE, etc. The DICOM
	// spec is particularly moronic here, since we could just have specified
	// the transfer syntax per data sent.
	TransferSyntaxes []string

	// PresentationContexts, when non-empty, replaces SOPClasses and
	// TransferSyntaxes: each entry is proposed as one presentation context
	// offering exactly its transfer syntaxes, verbatim — never canonicalised,
	// which TransferSyntaxes are (every compressed syntax becomes Explicit VR
	// Little Endian there) — and several entries may share a SOP class. For
	// sending stored data sets as they are with CStoreRaw (dicomqr local
	// patch).
	PresentationContexts []PresentationContextSpec
}

// PresentationContextSpec is one presentation context a ServiceUser proposes:
// a SOP class and the transfer syntaxes offered for it, most preferred first
// (dicomqr local patch).
type PresentationContextSpec struct {
	AbstractSyntax   string
	TransferSyntaxes []string
}

// maxPresentationContexts is the A-ASSOCIATE-RQ limit: context IDs are the odd
// numbers 1-255 (PS3.8 9.3.2.2).
const maxPresentationContexts = 128

// contexts is what the association request proposes: PresentationContexts
// when set, otherwise one context per SOPClasses entry offering every
// TransferSyntaxes entry.
func (params *ServiceUserParams) contexts() []PresentationContextSpec {
	if len(params.PresentationContexts) > 0 {
		return params.PresentationContexts
	}
	contexts := make([]PresentationContextSpec, len(params.SOPClasses))
	for i, sop := range params.SOPClasses {
		contexts[i] = PresentationContextSpec{AbstractSyntax: sop, TransferSyntaxes: params.TransferSyntaxes}
	}
	return contexts
}

func validateServiceUserParams(params *ServiceUserParams) error {
	if params.CalledAETitle == "" {
		params.CalledAETitle = "unknown-called-ae"
	}
	if params.CallingAETitle == "" {
		params.CallingAETitle = "unknown-calling-ae"
	}
	if len(params.PresentationContexts) > 0 {
		if len(params.PresentationContexts) > maxPresentationContexts {
			return fmt.Errorf("ServiceUserParams.PresentationContexts: %d contexts, at most %d allowed",
				len(params.PresentationContexts), maxPresentationContexts)
		}
		for _, pc := range params.PresentationContexts {
			if pc.AbstractSyntax == "" || len(pc.TransferSyntaxes) == 0 {
				return fmt.Errorf("ServiceUserParams.PresentationContexts: %+v lacks a SOP class or a transfer syntax", pc)
			}
		}
		return nil
	}
	if len(params.SOPClasses) == 0 {
		return fmt.Errorf("Empty ServiceUserParams.SOPClasses")
	}
	if len(params.TransferSyntaxes) == 0 {
		params.TransferSyntaxes = dicomio.StandardTransferSyntaxes
	} else {
		for i, uid := range params.TransferSyntaxes {
			canonicalUID, err := dicomio.CanonicalTransferSyntaxUID(uid)
			if err != nil {
				return err
			}
			params.TransferSyntaxes[i] = canonicalUID
		}
	}
	return nil
}

// NewServiceUser creates a new ServiceUser. The caller must call either
// Connect() or SetConn() before calling any other method, such as Cstore.
func NewServiceUser(params ServiceUserParams) (*ServiceUser, error) {
	// Ensure commandset tag dictionary initialized
	commandset.Init()
	if err := validateServiceUserParams(&params); err != nil {
		return nil, err
	}
	mu := &sync.Mutex{}
	label := newUID("user")
	su := &ServiceUser{
		label:    label,
		upcallCh: make(chan upcallEvent, 128),
		disp:     newServiceDispatcher(label),
		mu:       mu,
		cond:     sync.NewCond(mu),
		status:   serviceUserInitial,
		closed:   make(chan struct{}),
	}
	go runStateMachineForServiceUser(params, su.upcallCh, su.disp.downcallCh, label)
	go func() {
		for event := range su.upcallCh {
			if event.eventType == upcallEventHandshakeCompleted {
				su.mu.Lock()
				doassert(su.cm == nil)
				su.status = serviceUserAssociationActive
				su.cond.Broadcast()
				su.cm = event.cm
				doassert(su.cm != nil)
				su.mu.Unlock()
				continue
			}
			if event.eventType == upcallEventRejected {
				su.mu.Lock()
				su.rejected = event.rejection
				su.mu.Unlock()
				continue
			}
			doassert(event.eventType == upcallEventData)
			su.disp.handleEvent(event)
		}
		dicomlog.Vprintf(1, "dicom.serviceUser: dispatcher finished")
		su.disp.close()
		su.mu.Lock()
		su.cond.Broadcast()
		su.status = serviceUserClosed
		su.mu.Unlock()
		close(su.closed)
	}()
	return su, nil
}

// markClosed records that the association is gone, for a command that found its
// channel closed (dicomqr local patch). Upstream set the status without the
// lock, racing with the dispatcher's own write as it shuts down.
func (su *ServiceUser) markClosed() {
	su.mu.Lock()
	su.status = serviceUserClosed
	su.mu.Unlock()
}

func (su *ServiceUser) waitUntilReady() error {
	su.mu.Lock()
	defer su.mu.Unlock()
	for su.status <= serviceUserInitial {
		su.cond.Wait()
	}
	if su.status != serviceUserAssociationActive {
		// Will get an error when waiting for a response.
		if rj := su.rejected; rj != nil {
			err := &AssociationRejectedError{Result: rj.Result, Source: rj.Source, Reason: rj.Reason}
			dicomlog.Vprintf(0, "%v", err)
			return err
		}
		dicomlog.Vprintf(0, "dicom.serviceUser: Connection failed")
		return fmt.Errorf("dicom.serviceUser: Connection failed")
	}
	return nil
}

// Connect connects to the server at the given "host:port". Either Connect or
// SetConn must be before calling CStore, etc.
func (su *ServiceUser) Connect(serverAddr string) {
	if su.status != serviceUserInitial {
		panic(fmt.Sprintf("dicom.serviceUser: Connect called with wrong state: %v", su.status))
	}
	conn, err := net.Dial("tcp", serverAddr)
	if err != nil {
		dicomlog.Vprintf(0, "dicom.serviceUser: Connect(%s): %v", serverAddr, err)
		su.disp.downcallCh <- stateEvent{event: evt17, pdu: nil, err: err}
	} else {
		su.disp.downcallCh <- stateEvent{event: evt02, pdu: nil, err: nil, conn: conn}
	}
}

// SetConn instructs ServiceUser to use the given network connection to talk to
// the server. Either Connect or SetConn must be before calling CStore, etc.
func (su *ServiceUser) SetConn(conn net.Conn) {
	doassert(su.status == serviceUserInitial)
	su.disp.downcallCh <- stateEvent{event: evt02, pdu: nil, err: nil, conn: conn}
}

// CEcho send a C-ECHO request to the remote AE and waits for a
// response. Returns nil iff the remote AE responds ok.
func (su *ServiceUser) CEcho() error {
	err := su.waitUntilReady()
	if err != nil {
		return err
	}
	context, err := su.cm.lookupByAbstractSyntaxUID(dicomuid.VerificationSOPClass)
	if err != nil {
		return err
	}
	cs, err := su.disp.newCommand(su.cm, context)
	if err != nil {
		return err
	}
	defer su.disp.deleteCommand(cs)
	cs.sendMessage(
		&dimse.CEchoRq{
			AffectedSOPClassUID: context.abstractSyntaxUID,
			MessageID:           cs.messageID,
			CommandDataSetType:  dimse.CommandDataSetTypeNull,
		}, nil)
	event, ok := <-cs.upcallCh
	if !ok {
		return fmt.Errorf("Failed to receive C-ECHO response")
	}
	resp, ok := event.command.(*dimse.CEchoRsp)
	if !ok {
		return fmt.Errorf("Invalid response for C-ECHO: %v", event.command)
	}
	if resp.Status.Status != dimse.StatusSuccess {
		err = fmt.Errorf("Non-OK status in C-ECHO response: %+v", resp.Status)
	}
	return err
}

// CStore issues a C-STORE request to transfer "ds" in remove peer.  It blocks
// until the operation finishes.
//
// REQUIRES: Connect() or SetConn has been called.
func (su *ServiceUser) CStore(ds *dicom.DataSet) error {
	err := su.waitUntilReady()
	if err != nil {
		return err
	}
	doassert(su.cm != nil)

	var sopClassUID string
	if sopClassUIDElem, err := ds.FindElementByTag(dicomtag.MediaStorageSOPClassUID); err != nil {
		return err
	} else if sopClassUID, err = sopClassUIDElem.GetString(); err != nil {
		return err
	}
	context, err := su.cm.lookupByAbstractSyntaxUID(sopClassUID)
	if err != nil {
		return err
	}
	cs, err := su.disp.newCommand(su.cm, context)
	if err != nil {
		return err
	}
	if err != nil {
		dicomlog.Vprintf(0, "dicom.serviceUser: C-STORE: sop class %v not found in context %v", sopClassUID, err)
		return err
	}
	defer su.disp.deleteCommand(cs)
	return runCStoreOnAssociation(cs.upcallCh, su.disp.downcallCh, su.cm, cs.messageID, ds)
}

// CStoreRaw issues a C-STORE request sending an already-encoded dataset
// verbatim — no parse, no re-encode, so the wire bytes are exactly the stored
// file's. data must be the dataset portion only (File Meta group stripped),
// encoded in transferSyntaxUID. It goes out on the accepted context whose
// transfer syntax is exactly transferSyntaxUID. When there is none, nothing
// is sent: a *SOPClassNotAcceptedError if no context for sopClassUID was
// accepted, otherwise a *TransferSyntaxMismatchError listing the syntaxes
// that were, so the caller may convert the dataset and retry. Local addition
// (dicomqr Phase 1 of the DICOM library standardization).
//
// The match is exact. It used to canonicalise transferSyntaxUID first, which
// turns every compressed syntax into Explicit VR Little Endian, so JPEG 2000
// bytes went out on an Explicit VR LE context and the receiver stored them
// under that label.
//
// AcceptedTransferSyntaxes waits until the association is established, then
// returns the transfer syntaxes the peer accepted for sopClassUID, in
// context-ID order, and whether the class was proposed at all — what CStoreRaw
// consults before sending (dicomqr local patch). Exposed so a sender can tell,
// before a file's turn comes, that it must be converted, and convert it while
// the previous file is still on the wire. err is the association's failure
// (refused, closed), as CStoreRaw would report it.
//
// REQUIRES: Connect() or SetConn has been called.
func (su *ServiceUser) AcceptedTransferSyntaxes(sopClassUID string) (accepted []string, proposed bool, err error) {
	if err := su.waitUntilReady(); err != nil {
		return nil, false, err
	}
	accepted, proposed = su.cm.acceptedSyntaxesFor(sopClassUID)
	return accepted, proposed, nil
}

// ConversionTarget is the syntax CStoreRaw names (TransferSyntaxMismatchError.
// Negotiated) for a data set the peer did not accept in its own syntax, given
// the syntaxes it did accept for the class (dicomqr local patch): one rule, so
// a sender converting ahead converts into what a refusal would have named.
func ConversionTarget(accepted []string) string {
	return preferredConversionTarget(accepted)
}

// REQUIRES: Connect() or SetConn has been called.
func (su *ServiceUser) CStoreRaw(sopClassUID, sopInstanceUID, transferSyntaxUID string, data []byte) error {
	err := su.waitUntilReady()
	if err != nil {
		return err
	}
	doassert(su.cm != nil)
	context, ok := su.cm.lookupAccepted(sopClassUID, transferSyntaxUID)
	if !ok {
		accepted, proposed := su.cm.acceptedSyntaxesFor(sopClassUID)
		if len(accepted) == 0 {
			return &SOPClassNotAcceptedError{SOPClass: sopClassUID, Proposed: proposed}
		}
		return &TransferSyntaxMismatchError{
			Negotiated: preferredConversionTarget(accepted),
			Accepted:   accepted,
			File:       transferSyntaxUID,
		}
	}
	cs, err := su.disp.newCommand(su.cm, context)
	if err != nil {
		return err
	}
	defer su.disp.deleteCommand(cs)
	return runCStoreRawOnAssociation(cs.upcallCh, su.disp.downcallCh, su.cm, cs.messageID, context, sopInstanceUID, data)
}

// QRLevel is used to specify the element hierarchy assumed during C-FIND,
// C-GET, and C-MOVE. P3.4, C.3.
//
// http://dicom.nema.org/Dicom/2013/output/chtml/part04/sect_C.3.html
type QRLevel int
type qrOpType int

const (
	// QRLevelPatient chooses Patient-Root QR model.  P3.4, C.3.1
	QRLevelPatient QRLevel = iota

	// QRLevelStudy chooses Study-Root QR model.  P3.4, C.3.2
	QRLevelStudy

	// QRLevelSeries chooses Study-Root QR model, but using "SERIES" QueryRetrieveLevel.  P3.4, C.3.2
	QRLevelSeries

	// QRLevelPatientStudyOnly chooses the Patient/Study Only QR model (PS3.4, C.3.3 — retired).
	// Supports PATIENT and STUDY levels only; SERIES queries are not available.
	QRLevelPatientStudyOnly

	// QRLevelWorklist sends a Modality Worklist C-FIND (1.2.840.10008.5.1.4.31, PS3.4 K.4).
	// Only C-FIND is valid; QueryRetrieveLevel is not included in the identifier dataset.
	QRLevelWorklist

	qrOpCFind qrOpType = iota
	qrOpCGet
	qrOpCMove
)

// CFindResult is an object streamed by CFind method.
type CFindResult struct {
	// Exactly one of Err or Elements is set.
	Err      error
	Elements []*dicom.Element // Elements belonging to one dataset.
}

func encodeQRPayload(opType qrOpType, qrLevel QRLevel, filter []*dicom.Element, cm *contextManager) (contextManagerEntry, []byte, error) {
	var sopClassUID string
	var qrLevelString string
	switch qrLevel {
	case QRLevelPatient:
		switch opType {
		case qrOpCFind:
			sopClassUID = dicomuid.PatientRootQRFind
		case qrOpCGet:
			sopClassUID = dicomuid.PatientRootQRGet
		case qrOpCMove:
			sopClassUID = dicomuid.PatientRootQRMove
		}
		// Patient Root SOP class is used for the association context, but
		// QueryRetrieveLevel is STUDY — Patient Root supports study-level
		// queries and this app always retrieves studies, not patients.
		qrLevelString = "STUDY"
	case QRLevelStudy, QRLevelSeries:
		switch opType {
		case qrOpCFind:
			sopClassUID = dicomuid.StudyRootQRFind
		case qrOpCGet:
			sopClassUID = dicomuid.StudyRootQRGet
		case qrOpCMove:
			sopClassUID = dicomuid.StudyRootQRMove
		}
		qrLevelString = "STUDY"
		if qrLevel == QRLevelSeries {
			qrLevelString = "SERIES"
		}
	case QRLevelPatientStudyOnly:
		switch opType {
		case qrOpCFind:
			sopClassUID = "1.2.840.10008.5.1.4.1.2.3.1"
		case qrOpCGet:
			sopClassUID = "1.2.840.10008.5.1.4.1.2.3.3"
		case qrOpCMove:
			sopClassUID = "1.2.840.10008.5.1.4.1.2.3.2"
		}
		qrLevelString = "STUDY"
	case QRLevelWorklist:
		if opType != qrOpCFind {
			return contextManagerEntry{}, nil, fmt.Errorf("modality worklist does not support C-MOVE or C-GET")
		}
		sopClassUID = dicomuid.ModalityWorklistInformationFind
		qrLevelString = "" // worklist identifier dataset carries no QueryRetrieveLevel attribute (PS3.4 K.4)
	default:
		return contextManagerEntry{}, nil, fmt.Errorf("Invalid C-FIND QR lever: %d", qrLevel)
	}

	// Translate qrLevel to the sopclass and QRLevel elem.
	// Encode the C-FIND DIMSE command.
	context, err := cm.lookupByAbstractSyntaxUID(sopClassUID)
	if err != nil {
		// PACS rejected the primary SOP class — try the other info model.
		var fallbackUID string
		switch sopClassUID {
		case dicomuid.StudyRootQRFind:
			fallbackUID = dicomuid.PatientRootQRFind
		case dicomuid.StudyRootQRMove:
			fallbackUID = dicomuid.PatientRootQRMove
		case dicomuid.StudyRootQRGet:
			fallbackUID = dicomuid.PatientRootQRGet
		case dicomuid.PatientRootQRFind:
			if qrLevelString != "PATIENT" {
				fallbackUID = dicomuid.StudyRootQRFind
			}
		case dicomuid.PatientRootQRMove:
			if qrLevelString != "PATIENT" {
				fallbackUID = dicomuid.StudyRootQRMove
			}
		case dicomuid.PatientRootQRGet:
			if qrLevelString != "PATIENT" {
				fallbackUID = dicomuid.StudyRootQRGet
			}
		}
		if fallbackUID != "" {
			context, err = cm.lookupByAbstractSyntaxUID(fallbackUID)
		}
		if err != nil {
			return context, nil, err
		}
	}

	// Collect all identifier elements, appending QueryRetrieveLevel if absent.
	allElems := make([]*dicom.Element, 0, len(filter)+1)
	foundQRLevel := false
	for _, elem := range filter {
		if elem.Tag == dicomtag.QueryRetrieveLevel {
			foundQRLevel = true
		}
		allElems = append(allElems, elem)
	}
	if !foundQRLevel && qrLevelString != "" {
		allElems = append(allElems, dicom.MustNewElement(dicomtag.QueryRetrieveLevel, qrLevelString))
	}
	// DICOM PS3.5 §7.1: elements must be in ascending tag order.
	sort.Slice(allElems, func(i, j int) bool {
		ti, tj := allElems[i].Tag, allElems[j].Tag
		if ti.Group != tj.Group {
			return ti.Group < tj.Group
		}
		return ti.Element < tj.Element
	})
	dataEncoder := dicomio.NewBytesEncoderWithTransferSyntax(context.transferSyntaxUID)
	for _, elem := range allElems {
		dicomlog.Vprintf(2, "dicom.serviceUser: Add QR payload: %v", elem)
		dicom.WriteElement(dataEncoder, elem)
	}
	if err := dataEncoder.Error(); err != nil {
		return context, nil, err
	}
	return context, dataEncoder.Bytes(), err
}

// CFind issues a C-FIND request. Returns a channel that streams sequence of
// either an error or a dataset found. The caller MUST read all responses from
// the channel before issuing any other DIMSE command (C-FIND, C-STORE, etc).
//
// The param sopClassUID is one of the UIDs defined in sopclass.QRFindClasses.
// filter is the list of elements to match and retrieve.
//
// REQUIRES: Connect() or SetConn has been called.
func (su *ServiceUser) CFind(qrLevel QRLevel, filter []*dicom.Element) chan CFindResult {
	ch := make(chan CFindResult, 128)
	err := su.waitUntilReady()
	if err != nil {
		ch <- CFindResult{Err: err}
		close(ch)
		return ch
	}
	context, payload, err := encodeQRPayload(qrOpCFind, qrLevel, filter, su.cm)
	if err != nil {
		ch <- CFindResult{Err: err}
		close(ch)
		return ch
	}
	cs, err := su.disp.newCommand(su.cm, context)
	if err != nil {
		ch <- CFindResult{Err: err}
		close(ch)
		return ch
	}
	go func() {
		defer close(ch)
		defer su.disp.deleteCommand(cs)
		cs.sendMessage(
			&dimse.CFindRq{
				AffectedSOPClassUID: context.abstractSyntaxUID,
				MessageID:           cs.messageID,
				CommandDataSetType:  dimse.CommandDataSetTypeNonNull,
			},
			payload)
		for {
			event, ok := <-cs.upcallCh
			if !ok {
				su.markClosed()
				ch <- CFindResult{Err: fmt.Errorf("Connection closed while waiting for C-FIND response")}
				break
			}
			doassert(event.eventType == upcallEventData)
			doassert(event.command != nil)
			resp, ok := event.command.(*dimse.CFindRsp)
			if !ok {
				ch <- CFindResult{Err: fmt.Errorf("Found wrong response for C-FIND: %v", event.command)}
				break
			}
			var payload []byte
			if event.data != nil {
				// The buffer itself (dicomqr local patch): no copy, and valid
				// until the Ack below.
				payload, _ = event.data.Bytes()
			}
			// 0xFF00 = Pending; 0xFF01 = Pending with warnings (PS3.7 C.4.1).
			// Only pending responses carry dataset results; the final success
			// response (0x0000) is a terminator with no dataset and must not
			// be emitted as a result.
			isPending := resp.Status.Status == dimse.StatusPending ||
				resp.Status.Status == 0xFF01
			if isPending {
				elems, err := readElementsInBytes(payload, context.transferSyntaxUID)
				if err != nil {
					dicomlog.Vprintf(0, "dicom.serviceUser: Failed to decode C-FIND response: %v %v", resp.String(), err)
					ch <- CFindResult{Err: err}
				} else {
					ch <- CFindResult{Elements: elems}
				}
			}
			if event.data != nil {
				_ = event.data.Ack()
			}
			if !isPending {
				if resp.Status.Status != dimse.StatusSuccess {
					ch <- CFindResult{Err: &CFindStatusError{Status: resp.Status}}
				}
				break
			}
		}
	}()
	return ch
}

// CFindStatusError is a C-FIND the peer answered with a non-success final
// status (dicomqr local patch). The association is intact — only this query
// failed — so a caller sending several over one association can carry on with
// the next, where an error from the association itself ends them all. Upstream
// returned an untyped error, indistinguishable from the latter.
type CFindStatusError struct {
	Status dimse.Status
}

func (e *CFindStatusError) Error() string {
	return fmt.Sprintf("C-FIND failed with status %04XH: %v", uint16(e.Status.Status), e.Status.ErrorComment)
}

// CGet runs a C-GET command. It calls "cb" sequentially for every dataset
// received. "cb" should return dimse.Success iff the data was successfully and
// stably written. This function blocks until it receives all datasets from the
// server.
//
// The "data" arg to "cb" is the serialized dataset, encoded according to
// transferSyntaxUID.
//
// TODO(saito) We should parse the data into DataSet before passing to "cb".
func (su *ServiceUser) CGet(qrLevel QRLevel, filter []*dicom.Element,
	cb func(transferSyntaxUID, sopClassUID, sopInstanceUID string, data []byte) dimse.Status) error {
	return su.CGetWithProgress(qrLevel, filter, nil, cb)
}

// CGetWithProgress is CGet with an onProgress callback reporting the
// sub-operation counts carried in every C-GET-RSP, pending and final,
// mirroring CMove's onProgress (dicomqr local patch). onProgress may be nil.
func (su *ServiceUser) CGetWithProgress(qrLevel QRLevel, filter []*dicom.Element,
	onProgress func(CMoveProgress),
	cb func(transferSyntaxUID, sopClassUID, sopInstanceUID string, data []byte) dimse.Status) error {
	err := su.waitUntilReady()
	if err != nil {
		return err
	}
	context, payload, err := encodeQRPayload(qrOpCGet, qrLevel, filter, su.cm)
	if err != nil {
		return err
	}
	cs, err := su.disp.newCommand(su.cm, context)
	if err != nil {
		return err
	}
	defer su.disp.deleteCommand(cs)

	handleCStore := func(msg dimse.Message, data *dimse.DimseCommand, cs *serviceCommandState) {
		c := msg.(*dimse.CStoreRq)
		var payload []byte
		if data != nil {
			// The buffer itself, not a copy (dicomqr local patch); the
			// callback consumes it before the Ack below releases it.
			var _err error
			payload, _err = data.Bytes()
			if _err != nil {
				payload = nil
			}
		}
		// cs.context is the storage presentation context this sub-operation
		// arrived on — its negotiated transfer syntax describes the payload.
		// The enclosing C-GET context's syntax (`context`) only describes the
		// QR identifier and may differ (e.g. Explicit VR LE for the QR context
		// while the instance arrives as JPEG 2000).
		status := cb(
			cs.context.transferSyntaxUID,
			c.AffectedSOPClassUID,
			c.AffectedSOPInstanceUID,
			payload)
		resp := &dimse.CStoreRsp{
			AffectedSOPClassUID:       c.AffectedSOPClassUID,
			MessageIDBeingRespondedTo: c.MessageID,
			CommandDataSetType:        dimse.CommandDataSetTypeNull,
			AffectedSOPInstanceUID:    c.AffectedSOPInstanceUID,
			Status:                    status,
		}
		cs.sendMessage(resp, nil)

		if data != nil {
			_ = data.Ack()
		}
	}
	su.disp.registerCallback(dimse.CommandFieldCStoreRq, handleCStore)
	defer su.disp.unregisterCallback(dimse.CommandFieldCStoreRq)
	cs.sendMessage(
		&dimse.CGetRq{
			AffectedSOPClassUID: context.abstractSyntaxUID,
			MessageID:           cs.messageID,
			CommandDataSetType:  dimse.CommandDataSetTypeNonNull,
		},
		payload)
	for {
		event, ok := <-cs.upcallCh
		if !ok {
			su.markClosed()
			return fmt.Errorf("Connection closed while waiting for C-GET response")
		}
		doassert(event.eventType == upcallEventData)
		doassert(event.command != nil)
		resp, ok := event.command.(*dimse.CGetRsp)
		if !ok {
			return fmt.Errorf("Found wrong response for C-GET: %v", event.command)
		}
		if onProgress != nil {
			onProgress(CMoveProgress{
				Remaining: int(resp.NumberOfRemainingSuboperations),
				Completed: int(resp.NumberOfCompletedSuboperations),
				Failed:    int(resp.NumberOfFailedSuboperations),
				Warning:   int(resp.NumberOfWarningSuboperations),
			})
		}
		if resp.Status.Status != dimse.StatusPending {
			if resp.Status.Status != 0 {
				// 0xBxxx are DICOM warning statuses (e.g. 0xB000 Sub-operations
				// Complete with Failures). The transfer finished; treat as
				// success, mirroring the C-MOVE handling.
				if resp.Status.Status&0xF000 == 0xB000 {
					dicomlog.Vprintf(0, "dicom.serviceUser: C-GET completed with warning status 0x%04X (%d of %d sub-operations failed)",
						uint16(resp.Status.Status), resp.NumberOfFailedSuboperations,
						resp.NumberOfFailedSuboperations+resp.NumberOfCompletedSuboperations+resp.NumberOfWarningSuboperations)
					break
				}
				e := fmt.Errorf("Received C-GET error: %+v", resp)
				dicomlog.Vprintf(0, "dicom.serviceUser: C-GET: %v", e)
				return e
			}
			break
		}
	}
	return nil
}

// CMoveProgress holds sub-operation counts delivered in each C-MOVE-RSP pending
// response. All counts are zero until the PACS begins dispatching sub-operations.
type CMoveProgress struct {
	Remaining int
	Completed int
	Failed    int
	Warning   int
}

// CMove issues a C-MOVE-RQ, directing the PACS to push matching files to
// moveDestination. onProgress is invoked for every C-MOVE-RSP pending response
// and may be nil. Returns nil when the final response carries StatusSuccess.
//
// REQUIRES: Connect() or SetConn has been called.
func (su *ServiceUser) CMove(qrLevel QRLevel, moveDestination string, filter []*dicom.Element, onProgress func(CMoveProgress)) error {
	err := su.waitUntilReady()
	if err != nil {
		return err
	}
	context, payload, err := encodeQRPayload(qrOpCMove, qrLevel, filter, su.cm)
	if err != nil {
		return err
	}
	cs, err := su.disp.newCommand(su.cm, context)
	if err != nil {
		return err
	}
	defer su.disp.deleteCommand(cs)
	cs.sendMessage(
		&dimse.CMoveRq{
			AffectedSOPClassUID: context.abstractSyntaxUID,
			MessageID:           cs.messageID,
			Priority:            0x0000, // MEDIUM per PS3.7 C.3.2.1
			MoveDestination:     moveDestination,
			CommandDataSetType:  dimse.CommandDataSetTypeNonNull,
		},
		payload)
	for {
		event, ok := <-cs.upcallCh
		if !ok {
			su.markClosed()
			return fmt.Errorf("dicom.serviceUser: connection closed waiting for C-MOVE response")
		}
		resp, ok := event.command.(*dimse.CMoveRsp)
		if !ok {
			return fmt.Errorf("dicom.serviceUser: unexpected response for C-MOVE: %v", event.command)
		}
		if onProgress != nil {
			onProgress(CMoveProgress{
				Remaining: int(resp.NumberOfRemainingSuboperations),
				Completed: int(resp.NumberOfCompletedSuboperations),
				Failed:    int(resp.NumberOfFailedSuboperations),
				Warning:   int(resp.NumberOfWarningSuboperations),
			})
		}
		if event.data != nil {
			_ = event.data.Ack()
		}
		if resp.Status.Status != dimse.StatusPending {
			if resp.Status.Status != dimse.StatusSuccess {
				// 0xBxxx are DICOM warning statuses (e.g. 0xB000 Sub-operations
				// Complete with Failures). The transfer finished; treat as success.
				if resp.Status.Status&0xF000 == 0xB000 {
					// Convert to a plain integer first: StatusCode implements
					// fmt.Stringer, and %X on a Stringer hex-dumps the String()
					// bytes instead of printing the numeric code.
					dicomlog.Vprintf(0, "dicom.serviceUser: C-MOVE completed with warning status 0x%04X (%d of %d sub-operations failed)",
						uint16(resp.Status.Status), resp.NumberOfFailedSuboperations,
						resp.NumberOfFailedSuboperations+resp.NumberOfCompletedSuboperations+resp.NumberOfWarningSuboperations)
					return nil
				}
				return fmt.Errorf("dicom.serviceUser: C-MOVE failed: %v", resp.Status)
			}
			return nil
		}
	}
}

// Release shuts down the connection. It must be called exactly once.  After
// Release(), no other operation can be performed on the ServiceUser object.
func (su *ServiceUser) Release() {
	su.disp.downcallCh <- stateEvent{event: evt11}
	su.mu.Lock()
	defer su.mu.Unlock()
	su.status = serviceUserClosed
	su.cond.Broadcast()
	su.disp.close()
}

// ReleaseAndWait releases the association like Release, then waits — at most
// timeout — until the transport connection has actually closed (dicomqr local
// patch). Release only queues the A-RELEASE-RQ; a caller that opens its next
// association straight afterwards briefly holds two, which a server enforcing
// a per-AE association limit may refuse.
func (su *ServiceUser) ReleaseAndWait(timeout time.Duration) {
	su.Release()
	select {
	case <-su.closed:
	case <-time.After(timeout):
	}
}

// Abort tears the association down immediately with an A-ABORT PDU and closes
// the transport connection (dicomqr local patch). Unlike Release, it does not
// wait for the peer to acknowledge: any DIMSE operation blocked waiting for a
// response is unblocked with a "connection closed" error. Use it to recover
// from a peer that has stopped responding mid-operation — e.g. a PACS whose
// C-MOVE agent stalls on non-image objects. Safe to call concurrently with,
// or after, Release.
func (su *ServiceUser) Abort() {
	select {
	case su.disp.downcallCh <- stateEvent{event: evt15}:
	default:
		// State machine already gone or the channel is saturated during a
		// wedge — disp.close() below still unblocks all pending commands.
	}
	su.mu.Lock()
	defer su.mu.Unlock()
	su.status = serviceUserClosed
	su.cond.Broadcast()
	su.disp.close()
}
