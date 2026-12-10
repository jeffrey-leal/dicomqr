package main

// The JSON sidecar beside a NIfTI file: the acquisition details a NIfTI header
// has no room for, under the key names and units dcm2niix (and BIDS) use, so
// scripts written for dcm2niix's sidecars read these unchanged.
//
// What goes in is a fixed list approved field by field (user decision
// 2026-12-10), not "everything but the identifiers": acquisition physics and
// scaling, equipment, the series' own description and numbering, and four
// groups the user chose to include — scanner and site (institution,
// department, station, device serial number), times of day (series and
// acquisition time, never a date), patient weight and height, and the study,
// procedure and protocol descriptions. Names, IDs, dates, birth date and UIDs
// are never written; a field that is not on the list cannot reach the file by
// accident, because nothing here copies a header wholesale.
//
// Values are written as the header states them, converted only to BIDS units
// (milliseconds to seconds, Bq to MBq); a value the header lacks is left out
// rather than guessed. Series-level values come from the volume's
// first-acquired image; times and PET frame timing come from the plan, which
// read every image. BIDS' PET timing is relative to the series start: ScanStart
// is the first frame's start, and a decay correction to the START of the scan
// is ImageDecayCorrectionTime 0, as dcm2niix writes both.

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"strings"

	sdicom "github.com/suyashkumar/dicom"
	"github.com/suyashkumar/dicom/pkg/tag"
)

// sidecarField is one key and its value, kept in the order written.
type sidecarField struct {
	key string
	val any
}

// tidyNumber rounds float noise out of a converted value (93 ms / 1000 must
// read 0.093) by keeping twelve significant digits.
func tidyNumber(x float64) float64 {
	if x == 0 || math.IsNaN(x) || math.IsInf(x, 0) {
		return x
	}
	f, err := strconv.ParseFloat(strconv.FormatFloat(x, 'g', 12, 64), 64)
	if err != nil {
		return x
	}
	return f
}

// bidsTime writes a DICOM TM as dcm2niix does: HH:MM:SS, then the fraction
// padded to six digits when the header gives one; "" when it is not a time.
func bidsTime(tm string) string {
	t := strings.ReplaceAll(strings.TrimSpace(tm), ":", "")
	whole, frac, hasFrac := strings.Cut(t, ".")
	if len(whole) != 6 || math.IsNaN(dicomTimeSeconds(t)) {
		return ""
	}
	out := whole[0:2] + ":" + whole[2:4] + ":" + whole[4:6]
	if hasFrac && frac != "" {
		if len(frac) < 6 {
			frac += strings.Repeat("0", 6-len(frac))
		}
		out += "." + frac
	}
	return out
}

// petUnits names a PET Units (0054,1001) code as BIDS does where it has a
// name, the code itself otherwise.
func petUnits(code string) string {
	switch strings.ToUpper(code) {
	case "BQML":
		return "Bq/mL"
	}
	return code
}

// niftiSidecarJSON builds the sidecar of v from ds, the header of its first
// image.
func niftiSidecarJSON(ds *sdicom.Dataset, v *niftiVolume) []byte {
	var fields []sidecarField
	add := func(key string, val any) { fields = append(fields, sidecarField{key, val}) }
	joined := func(d *sdicom.Dataset, t tag.Tag) string {
		var parts []string
		for _, s := range datasetStrings(d, t) {
			if s = strings.TrimSpace(s); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, `\`)
	}
	str := func(key string, d *sdicom.Dataset, t tag.Tag) {
		if s := joined(d, t); s != "" {
			add(key, s)
		}
	}
	num := func(key string, d *sdicom.Dataset, t tag.Tag, scale float64) {
		if x, ok := datasetFloat(d, t); ok && !math.IsNaN(x) && !math.IsInf(x, 0) {
			add(key, tidyNumber(x*scale))
		}
	}
	modality := strings.ToUpper(datasetString(ds, tag.Modality))
	mr, pet := modality == "MR", modality == "PT"

	str("Modality", ds, tag.Modality)
	if mr {
		num("MagneticFieldStrength", ds, tag.MagneticFieldStrength, 1)
		num("ImagingFrequency", ds, tag.ImagingFrequency, 1)
	}
	str("Manufacturer", ds, tag.Manufacturer)
	str("ManufacturersModelName", ds, tag.ManufacturerModelName)
	str("InstitutionName", ds, tag.InstitutionName)
	str("InstitutionalDepartmentName", ds, tag.InstitutionalDepartmentName)
	str("DeviceSerialNumber", ds, tag.DeviceSerialNumber)
	str("StationName", ds, tag.StationName)
	str("BodyPart", ds, tag.BodyPartExamined)
	str("PatientPosition", ds, tag.PatientPosition)
	num("PatientWeight", ds, tag.PatientWeight, 1)
	num("PatientSize", ds, tag.PatientSize, 1)
	str("ProcedureStepDescription", ds, tag.PerformedProcedureStepDescription)
	str("SoftwareVersions", ds, tag.SoftwareVersions)
	if mr {
		str("MRAcquisitionType", ds, tag.MRAcquisitionType)
	}
	str("StudyDescription", ds, tag.StudyDescription)
	str("SeriesDescription", ds, tag.SeriesDescription)
	str("ProtocolName", ds, tag.ProtocolName)
	if mr {
		str("ScanningSequence", ds, tag.ScanningSequence)
		str("SequenceVariant", ds, tag.SequenceVariant)
		str("ScanOptions", ds, tag.ScanOptions)
		str("SequenceName", ds, tag.SequenceName)
	}
	if it := trimmedStrings(datasetStrings(ds, tag.ImageType)); len(it) > 0 {
		add("ImageType", it)
	}
	num("SeriesNumber", ds, tag.SeriesNumber, 1)
	if s := bidsTime(datasetString(ds, tag.SeriesTime)); s != "" {
		add("SeriesTime", s)
	}
	acq := v.acqTime
	if acq == "" {
		acq = datasetString(ds, tag.AcquisitionTime)
	}
	if s := bidsTime(acq); s != "" {
		add("AcquisitionTime", s)
	}
	num("AcquisitionNumber", ds, tag.AcquisitionNumber, 1)
	// The mapping a Philips image's scaling may come from (philipsRealWorldScaling),
	// written whether or not it was used, as dcm2niix does.
	if isPhilips(datasetString(ds, tag.Manufacturer)) {
		if slope, inter, ok := philipsRealWorldMapping(ds); ok {
			add("PhilipsRWVSlope", tidyNumber(slope))
			add("PhilipsRWVIntercept", tidyNumber(inter))
		}
	}

	str("ConvolutionKernel", ds, tag.ConvolutionKernel)
	if modality == "CT" {
		num("ExposureTime", ds, tag.ExposureTime, 0.001)
		num("XRayTubeCurrent", ds, tag.XRayTubeCurrent, 1)
		num("XRayExposure", ds, tag.Exposure, 1)
		num("KVP", ds, tag.KVP, 1)
		num("CTDIvol", ds, tag.CTDIvol, 1)
	}

	// The tracer, for PET and NM alike.
	if items := sequenceItems(ds, tag.RadiopharmaceuticalInformationSequence); len(items) > 0 {
		rp := items[0]
		str("TracerName", rp, tag.Radiopharmaceutical)
		// "^18^Fluorine": the carets mark a superscript, which dcm2niix
		// drops, and so do scripts matching "18Fluorine".
		if codes := sequenceItems(rp, tag.RadionuclideCodeSequence); len(codes) > 0 {
			if s := strings.ReplaceAll(joined(codes[0], tag.CodeMeaning), "^", ""); s != "" {
				add("TracerRadionuclide", s)
			}
		}
		num("RadionuclidePositronFraction", rp, tag.RadionuclidePositronFraction, 1)
		if x, ok := datasetFloat(rp, tag.RadionuclideTotalDose); ok && x > 0 {
			add("InjectedRadioactivity", tidyNumber(x/1e6))
			add("InjectedRadioactivityUnits", "MBq")
		}
		num("RadionuclideHalfLife", rp, tag.RadionuclideHalfLife, 1)
	}
	if pet {
		num("DoseCalibrationFactor", ds, tag.DoseCalibrationFactor, 1)
		if u := datasetString(ds, tag.Units); u != "" {
			add("Units", petUnits(u))
		}
		if dc := datasetString(ds, tag.DecayCorrection); dc != "" {
			add("DecayCorrection", dc)
			add("ImageDecayCorrected", !strings.EqualFold(dc, "NONE"))
		}
		str("AttenuationCorrectionMethod", ds, tag.AttenuationCorrectionMethod)
		str("RandomsCorrectionMethod", ds, tag.RandomsCorrectionMethod)
		str("ScatterCorrectionMethod", ds, tag.ScatterCorrectionMethod)
		str("ReconstructionMethod", ds, tag.ReconstructionMethod)
		// One entry per time frame, a static series being one frame; a key
		// is written only when every frame has its value.
		frameArray := func(key string, get func(niftiFrameTiming) float64) {
			if len(v.timing) == 0 {
				return
			}
			vals := make([]float64, len(v.timing))
			for i, t := range v.timing {
				x := get(t)
				if math.IsNaN(x) || math.IsInf(x, 0) {
					return
				}
				vals[i] = tidyNumber(x)
			}
			add(key, vals)
		}
		frameArray("ScatterFraction", func(t niftiFrameTiming) float64 { return t.scatter })
		frameArray("DecayCorrectionFactor", func(t niftiFrameTiming) float64 { return t.decay })
		frameArray("FrameTimesStart", func(t niftiFrameTiming) float64 { return t.start })
		frameArray("FrameDuration", func(t niftiFrameTiming) float64 { return t.dur })
		frameArray("FrameReferenceTime", func(t niftiFrameTiming) float64 { return t.ref })
		if len(v.timing) > 0 && !math.IsNaN(v.timing[0].start) {
			add("ScanStart", tidyNumber(v.timing[0].start))
		}
		if strings.EqualFold(datasetString(ds, tag.DecayCorrection), "START") {
			add("ImageDecayCorrectionTime", 0)
		}
	}

	num("SliceThickness", ds, tag.SliceThickness, 1)
	num("SpacingBetweenSlices", ds, tag.SpacingBetweenSlices, 1)
	if mr {
		num("SAR", ds, tag.SAR, 1)
		num("EchoNumber", ds, tag.EchoNumbers, 1)
		num("EchoTime", ds, tag.EchoTime, 0.001)
		num("RepetitionTime", ds, tag.RepetitionTime, 0.001)
		num("InversionTime", ds, tag.InversionTime, 0.001)
		num("FlipAngle", ds, tag.FlipAngle, 1)
		num("PercentPhaseFOV", ds, tag.PercentPhaseFieldOfView, 1)
		num("PercentSampling", ds, tag.PercentSampling, 1)
		num("EchoTrainLength", ds, tag.EchoTrainLength, 1)
		num("PhaseEncodingSteps", ds, tag.NumberOfPhaseEncodingSteps, 1)
		num("PixelBandwidth", ds, tag.PixelBandwidth, 1)
		if axis := phaseEncodingAxis(datasetString(ds, tag.InPlanePhaseEncodingDirection), v.layout); axis != "" {
			add("PhaseEncodingAxis", axis)
		}
	}
	iop := datasetFloats(ds, tag.ImageOrientationPatient)
	if len(iop) < 6 {
		if det := sequenceItems(ds, tag.DetectorInformationSequence); len(det) > 0 {
			iop = datasetFloats(det[0], tag.ImageOrientationPatient)
		}
	}
	if len(iop) >= 6 {
		vals := make([]float64, 6)
		for i := range vals {
			vals[i] = tidyNumber(iop[i])
		}
		add("ImageOrientationPatientDICOM", vals)
	}
	if mr {
		str("InPlanePhaseEncodingDirectionDICOM", ds, tag.InPlanePhaseEncodingDirection)
	}
	add("ConversionSoftware", "dicomqr")
	add("ConversionSoftwareVersion", version)
	return encodeSidecar(fields)
}

// phaseEncodingAxis is BIDS' PhaseEncodingAxis — the file's voxel axis (i, j
// or k) the in-plane phase encoding runs along, without a polarity, which the
// standard header does not state; "" when not stated.
func phaseEncodingAxis(dir string, l volumeLayout) string {
	src := -1
	switch strings.ToUpper(strings.TrimSpace(dir)) {
	case "ROW":
		src = 0
	case "COL":
		src = 1
	}
	for j := 0; j < 3 && src >= 0; j++ {
		if l.src[j] == src {
			return string("ijk"[j])
		}
	}
	return ""
}

// encodeSidecar writes fields as one JSON object in their order, tab
// indented as dcm2niix's are, without HTML escaping.
func encodeSidecar(fields []sidecarField) []byte {
	var lines []string
	for _, f := range fields {
		var v bytes.Buffer
		enc := json.NewEncoder(&v)
		enc.SetEscapeHTML(false)
		enc.SetIndent("\t", "\t")
		if err := enc.Encode(f.val); err != nil {
			continue // only a NaN could fail, and none is ever added
		}
		key, _ := json.Marshal(f.key)
		lines = append(lines, "\t"+string(key)+": "+strings.TrimRight(v.String(), "\n"))
	}
	return []byte("{\n" + strings.Join(lines, ",\n") + "\n}\n")
}
