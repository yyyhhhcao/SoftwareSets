//go:build windows

package main

import (
	"fmt"
	"io"
	"net/url"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	mftEnumEx     = mfplat.NewProc("MFTEnumEx")
	mftTaskFree   = ole32.NewProc("CoTaskMemFree")
	mftVideoDec   = guid("{d6c02d4b-6833-45b4-971a-05a4b04bab91}") // MFT_CATEGORY_VIDEO_DECODER
	mftTransform  = guid("{bf94c121-5b05-4e6f-8000-ba598961414d}") // IID_IMFTransform
	mftFriendly   = guid("{314ffbae-5b41-4c95-9c19-4e7d586face3}") // MFT_FRIENDLY_NAME_Attribute
	mftCLSID      = guid("{6821c42b-65a4-4e82-99bc-9a88205ecd0c}") // MFT_TRANSFORM_CLSID_Attribute
	mftAsync      = guid("{f81a699a-649a-497d-8c73-29f8fed6ad7a}") // MF_TRANSFORM_ASYNC
	mftUnlock     = guid("{e5666d6b-3422-4eb6-a421-da7db1f8e207}") // MF_TRANSFORM_ASYNC_UNLOCK
	mftHardware   = guid("{2fb866ac-b078-4942-ab6c-003d05cda674}") // MFT_ENUM_HARDWARE_URL_Attribute
	mftMerit      = guid("{88a7cb15-7b07-4a34-9128-e64c6703c4d3}") // MFT_CODEC_MERIT_Attribute
	mftD3DAware   = guid("{eaa35c29-775e-488e-9b61-b3283e49583b}") // MF_SA_D3D_AWARE
	mftD3D11Aware = guid("{206b4fc8-fcf9-4c51-afe3-9764369e33a0}") // MF_SA_D3D11_AWARE
	mftUserData   = guid("{b6bc765f-4c3b-40a4-bd51-2535b66fe09d}") // MF_MT_USER_DATA
	mftSeqHeader  = guid("{3c036de7-3ad0-4c9e-9216-ee6d6ac21cb3}") // MF_MT_MPEG_SEQUENCE_HEADER
	mftProfile    = guid("{ad76a80b-2d5c-4e0b-b375-64e520137036}") // MF_MT_MPEG2_PROFILE
	mftLevel      = guid("{96f66574-11c5-4015-8666-bff516436da7}") // MF_MT_MPEG2_LEVEL
	mftMSHEVC     = guid("{420a51a3-d605-430c-b4fc-45274fa6c562}") // CLSID_MSH265DecoderMFT
	mftPersist    = guid("{0000010c-0000-0000-c000-000000000046}") // IID_IPersist
)

const (
	mftPlaybackFlags = 0x47 // SYNCMFT | ASYNCMFT | HARDWARE | SORTANDFILTER
	mftAllFlags      = 0x7f // Also include FIELDOFUSE, LOCALMFT, and TRANSCODE_ONLY.

	// Vtable indices from mfobjects.h and mftransform.h.
	mftGetAllocatedString = 13
	mftSetBlob            = 26
	mftActivateObject     = 33
	mftShutdownObject     = 34
	mftGetAttributes      = 8
	mftGetOutputType      = 14
	mftSetInputType       = 15
	mftSetOutputType      = 16
	mftProcessMessage     = 23
	mftSetD3DManager      = 0x2 // MFT_MESSAGE_SET_D3D_MANAGER

	mftAttrNotFound hresult = 0xc00d36e6 // MF_E_ATTRIBUTENOTFOUND
	mftNoMoreTypes  hresult = 0xc00d36b9 // MF_E_NO_MORE_TYPES
)

type mftFormat struct {
	name    string
	subtype windows.GUID
}

var (
	mftHEVC   = mftFormat{"HEVC", guid("{43564548-0000-0010-8000-00aa00389b71}")}
	mftHEVCES = mftFormat{"HEVC_ES", guid("{53564548-0000-0010-8000-00aa00389b71}")}
)

type mftIdentity struct {
	name    string
	nameHR  hresult
	clsid   windows.GUID
	clsidHR hresult
}

func mftProceduresAvailable(w io.Writer) bool {
	if runtime.GOARCH != "amd64" {
		fmt.Fprintln(w, "MFTEnumEx requires the Windows x64 ABI")
		return false
	}
	for _, proc := range []*windows.LazyProc{mftEnumEx, mftTaskFree} {
		if err := proc.Find(); err != nil {
			fmt.Fprintf(w, "%s lookup failed: %v\n", proc.Name, err)
			return false
		}
	}
	return true
}

func mftRegistrations(w io.Writer, format mftFormat, flags uintptr) []uintptr {
	input := struct{ major, subtype windows.GUID }{videoType, format.subtype} // MFT_REGISTER_TYPE_INFO
	var array uintptr
	var count uint32
	// Windows x64 passes the by-value category GUID through a 16-byte-aligned copy.
	var categoryStorage [31]byte
	start := unsafe.Pointer(&categoryStorage[0])
	category := unsafe.Add(start, -uintptr(start)&15)
	*(*windows.GUID)(category) = mftVideoDec
	r, _, _ := mftEnumEx.Call(uintptr(category), flags,
		uintptr(unsafe.Pointer(&input)), 0, uintptr(unsafe.Pointer(&array)), uintptr(unsafe.Pointer(&count)))
	hr := hresult(r)
	fmt.Fprintf(w, "MFTEnumEx input=%s (%s) flags=0x%02x HRESULT=%s count=%d\n", format.name, format.subtype, flags, hr, count)
	if array != 0 {
		defer mftTaskFree.Call(array)
	}
	if hr.failed() || count == 0 {
		return nil
	}
	if array == 0 {
		fmt.Fprintln(w, "  MFTEnumEx returned a null activation array with a nonzero count")
		return nil
	}
	// The Go slice retains the activation pointers after CoTaskMemFree releases the native array.
	return append([]uintptr(nil), unsafe.Slice((*uintptr)(cptr(array)), int(count))...)
}

func mftReleaseRegistrations(activations []uintptr) {
	for _, activation := range activations {
		release(activation)
	}
}

func mftStringAttr(object uintptr, key *windows.GUID) (string, hresult) {
	var ptr uintptr
	var n uint32
	hr := call(object, mftGetAllocatedString, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&n)))
	if ptr == 0 {
		return "", hr
	}
	defer mftTaskFree.Call(ptr)
	if hr.failed() {
		return "", hr
	}
	return windows.UTF16ToString(unsafe.Slice((*uint16)(cptr(ptr)), int(n))), hr
}

func mftPrintableHardware(value string) string {
	value = strings.TrimSpace(value)
	switch {
	case value == "":
		return "<empty>"
	case strings.HasPrefix(value, `\\`), strings.HasPrefix(value, `\??\`):
		return "<device symbolic link redacted>"
	case strings.Contains(value, "://"), strings.HasPrefix(value, "//"):
		return "<URI redacted>"
	}
	if parsed, err := url.Parse(value); err == nil && parsed.IsAbs() {
		return "<URI redacted>"
	}
	return "<opaque hardware label redacted>"
}

func mftGetIdentity(object uintptr) mftIdentity {
	var id mftIdentity
	id.name, id.nameHR = mftStringAttr(object, &mftFriendly)
	id.clsidHR = getGUID(object, &mftCLSID, &id.clsid)
	return id
}

func (id mftIdentity) print(w io.Writer) {
	if id.nameHR.failed() {
		fmt.Fprintf(w, "    FriendlyName HRESULT=%s\n", id.nameHR)
	} else {
		fmt.Fprintf(w, "    FriendlyName=%q HRESULT=%s\n", id.name, id.nameHR)
	}
	if id.clsidHR.failed() {
		fmt.Fprintf(w, "    CLSID HRESULT=%s\n", id.clsidHR)
	} else {
		fmt.Fprintf(w, "    CLSID=%s HRESULT=%s\n", id.clsid, id.clsidHR)
	}
}

func mftPrintUint32(w io.Writer, name string, value uint32, hr hresult) {
	if hr == mftAttrNotFound {
		fmt.Fprintf(w, "    %s=<missing> HRESULT=%s (MF_E_ATTRIBUTENOTFOUND)\n", name, hr)
	} else if hr.failed() {
		fmt.Fprintf(w, "    %s HRESULT=%s\n", name, hr)
	} else {
		fmt.Fprintf(w, "    %s=%d (0x%08x) HRESULT=%s\n", name, value, value, hr)
	}
}

func mftActivate(w io.Writer, activation uintptr) (uintptr, func()) {
	var transform uintptr
	hr := call(activation, mftActivateObject, uintptr(unsafe.Pointer(&mftTransform)), uintptr(unsafe.Pointer(&transform)))
	fmt.Fprintf(w, "    IMFActivate.ActivateObject(IMFTransform) HRESULT=%s\n", hr)
	if hr.failed() {
		return 0, nil
	}
	if transform == 0 {
		fmt.Fprintln(w, "    ActivateObject returned a null transform")
	}
	return transform, func() {
		hr := call(activation, mftShutdownObject)
		fmt.Fprintf(w, "    IMFActivate.ShutdownObject HRESULT=%s\n", hr)
		release(transform)
	}
}

func mftAttributes(w io.Writer, transform uintptr) uintptr {
	var attrs uintptr
	hr := call(transform, mftGetAttributes, uintptr(unsafe.Pointer(&attrs)))
	fmt.Fprintf(w, "    IMFTransform.GetAttributes HRESULT=%s\n", hr)
	if hr.failed() {
		return 0
	}
	if attrs == 0 {
		fmt.Fprintln(w, "    GetAttributes returned a null attribute store")
	}
	return attrs
}

func mftInspectRegistration(w io.Writer, activation uintptr) {
	mftGetIdentity(activation).print(w)
	link, linkHR := mftStringAttr(activation, &mftHardware)
	if linkHR.failed() {
		fmt.Fprintf(w, "    MFT_ENUM_HARDWARE_URL_Attribute HRESULT=%s\n", linkHR)
	} else {
		fmt.Fprintf(w, "    MFT_ENUM_HARDWARE_URL_Attribute=%s HRESULT=%s\n", mftPrintableHardware(link), linkHR)
	}
	var merit, async uint32
	meritHR := getUint32(activation, &mftMerit, &merit)
	mftPrintUint32(w, "activation MFT_CODEC_MERIT_Attribute", merit, meritHR)
	asyncHR := getUint32(activation, &mftAsync, &async)
	mftPrintUint32(w, "activation MF_TRANSFORM_ASYNC", async, asyncHR)
	var clsid windows.GUID
	clsidMissing := getGUID(activation, &mftCLSID, &clsid).failed()
	if !asyncHR.failed() && !clsidMissing {
		return
	}
	transform, shutdown := mftActivate(w, activation)
	if shutdown != nil {
		defer shutdown()
	}
	if transform == 0 {
		return
	}
	attrs := mftAttributes(w, transform)
	if attrs != 0 {
		defer release(attrs)
		if asyncHR.failed() {
			asyncHR = getUint32(attrs, &mftAsync, &async)
			mftPrintUint32(w, "transform MF_TRANSFORM_ASYNC", async, asyncHR)
		}
		if clsidMissing {
			hr := getGUID(attrs, &mftCLSID, &clsid)
			if !hr.failed() {
				fmt.Fprintf(w, "    transform CLSID=%s HRESULT=%s\n", clsid, hr)
				clsidMissing = false
			}
		}
	}
	if clsidMissing {
		persist, hr := query(transform, &mftPersist)
		if hr.failed() {
			fmt.Fprintf(w, "    transform CLSID unavailable: QueryInterface(IPersist)=%s\n", hr)
			return
		}
		defer release(persist)
		hr = call(persist, 3, uintptr(unsafe.Pointer(&clsid))) // IPersist.GetClassID
		fmt.Fprintf(w, "    IPersist.GetClassID=%s CLSID=%s\n", hr, clsid)
	}
}

func mftEnumerate(w io.Writer, es bool, flags uintptr) {
	if !mftProceduresAvailable(w) {
		return
	}
	format := mftHEVC
	if es {
		format = mftHEVCES
	}
	activations := mftRegistrations(w, format, flags)
	defer mftReleaseRegistrations(activations)
	for i, activation := range activations {
		fmt.Fprintf(w, "  registration[%d]\n", i)
		if activation == 0 {
			fmt.Fprintln(w, "    MFTEnumEx returned a null activation pointer")
			continue
		}
		mftInspectRegistration(w, activation)
	}
}

func (id mftIdentity) preference() int {
	name := strings.ToLower(strings.TrimSpace(id.name))
	switch {
	case strings.Contains(strings.ReplaceAll(name, " ", ""), "hevcvideoextension"):
		return 4
	case strings.Contains(name, "hevc") && (strings.Contains(name, "microsoft") || strings.Contains(name, "video extension")):
		return 3
	case !id.clsidHR.failed() && id.clsid == mftMSHEVC:
		return 2
	case name == "hevc video decoder mft":
		return 1
	default:
		return 0
	}
}

// mftProbe runs one case on the caller's COM thread. The caller isolates and time-bounds the case.
func mftProbe(w io.Writer, info hevcInfo, es bool, mode deviceMode) {
	if !mftProceduresAvailable(w) {
		return
	}
	format := mftHEVC
	if es {
		format = mftHEVCES
	}
	fmt.Fprintf(w, "Direct MFT probe input=%s source=%q frame=%dx%d level_idc=%d device=%s\n",
		format.name, info.FourCC, info.Width, info.Height, info.Level, mode)
	activations := mftRegistrations(w, format, mftPlaybackFlags)
	if len(activations) == 0 {
		activations = mftRegistrations(w, format, mftAllFlags)
	}
	defer mftReleaseRegistrations(activations)
	selected := -1
	var id mftIdentity
	for i, candidate := range activations {
		if candidate == 0 {
			continue
		}
		candidateID := mftGetIdentity(candidate)
		if selected < 0 || candidateID.preference() > id.preference() {
			selected, id = i, candidateID
		}
	}
	if selected < 0 {
		fmt.Fprintln(w, "  No decoder activation is available for this subtype")
		return
	}
	fmt.Fprintf(w, "  Selected registration[%d]\n", selected)
	id.print(w)
	var manager uintptr
	if mode != deviceNone {
		var cleanup func()
		var err error
		manager, cleanup, err = newDXGIManager(mode)
		if err != nil {
			fmt.Fprintf(w, "    Create DXGI device manager for %s: %v\n", mode, err)
			return
		}
		defer cleanup()
	}
	activation := activations[selected]
	transform, shutdown := mftActivate(w, activation)
	if shutdown != nil {
		defer shutdown()
	}
	if transform == 0 {
		return
	}
	mftConfigureTransform(w, activation, transform)
	if manager != 0 {
		// Send the requested manager even if awareness is missing so the probe records the MFT's response.
		hr := call(transform, mftProcessMessage, mftSetD3DManager, manager)
		fmt.Fprintf(w, "    ProcessMessage(MFT_MESSAGE_SET_D3D_MANAGER) HRESULT=%s\n", hr)
		if !hr.failed() {
			defer func() {
				hr := call(transform, mftProcessMessage, mftSetD3DManager, 0)
				fmt.Fprintf(w, "    ProcessMessage(MFT_MESSAGE_SET_D3D_MANAGER, NULL) HRESULT=%s\n", hr)
			}()
		}
	} else {
		fmt.Fprintln(w, "    ProcessMessage(MFT_MESSAGE_SET_D3D_MANAGER) skipped for device=none")
	}
	input, ok := mftInputType(w, info, format)
	defer release(input)
	if !ok {
		return
	}
	hr := call(transform, mftSetInputType, 0, input, 0)
	fmt.Fprintf(w, "    SetInputType(0) HRESULT=%s\n", hr)
	mftProbeOutput(w, transform)
}

func mftConfigureTransform(w io.Writer, activation, transform uintptr) {
	attrs := mftAttributes(w, transform)
	if attrs == 0 {
		return
	}
	defer release(attrs)
	var async uint32
	asyncHR := getUint32(attrs, &mftAsync, &async)
	mftPrintUint32(w, "transform MF_TRANSFORM_ASYNC", async, asyncHR)
	if asyncHR.failed() {
		asyncHR = getUint32(activation, &mftAsync, &async)
		mftPrintUint32(w, "activation MF_TRANSFORM_ASYNC", async, asyncHR)
	}
	if !asyncHR.failed() && async != 0 {
		hr := setUint32(attrs, &mftUnlock, 1)
		fmt.Fprintf(w, "    SetUINT32(MF_TRANSFORM_ASYNC_UNLOCK, 1) HRESULT=%s\n", hr)
	}
	var aware uint32
	hr := getUint32(attrs, &mftD3DAware, &aware)
	mftPrintUint32(w, "transform MF_SA_D3D_AWARE", aware, hr)
	hr = getUint32(attrs, &mftD3D11Aware, &aware)
	mftPrintUint32(w, "transform MF_SA_D3D11_AWARE", aware, hr)
}

func mftInputType(w io.Writer, info hevcInfo, format mftFormat) (uintptr, bool) {
	input, hr := createMediaType()
	fmt.Fprintf(w, "    MFCreateMediaType HRESULT=%s\n", hr)
	if hr.failed() || input == 0 {
		if !hr.failed() {
			fmt.Fprintln(w, "    MFCreateMediaType returned a null media type")
		}
		return input, false
	}
	majorHR := setGUID(input, &majorType, &videoType)
	subtypeHR := setGUID(input, &subtype, &format.subtype)
	sizeHR := setUint64(input, &frameSize, uint64(info.Width)<<32|uint64(info.Height))
	fmt.Fprintf(w, "    SetGUID(MF_MT_MAJOR_TYPE) HRESULT=%s\n    SetGUID(MF_MT_SUBTYPE) HRESULT=%s\n    SetUINT64(MF_MT_FRAME_SIZE) HRESULT=%s\n",
		majorHR, subtypeHR, sizeHR)
	ok := !majorHR.failed() && !subtypeHR.failed() && !sizeHR.failed()
	if info.Level != 0 {
		hr := setUint32(input, &mftLevel, uint32(info.Level))
		fmt.Fprintf(w, "    SetUINT32(MF_MT_MPEG2_LEVEL, %d) HRESULT=%s\n", info.Level, hr)
		ok = ok && !hr.failed()
	}
	if len(info.HVCC) >= 2 {
		profileIDC := info.HVCC[1] & 0x1f
		var profile uint32
		switch profileIDC {
		case 1, 2: // Main and Main10 share the H.265 and eAVEncH265VProfile values.
			profile = uint32(profileIDC)
		case 3:
			profile = 20 // eAVEncH265VProfile_MainStill_420_8
		}
		if profile != 0 {
			hr := setUint32(input, &mftProfile, profile)
			fmt.Fprintf(w, "    SetUINT32(MF_MT_MPEG2_PROFILE, %d) HRESULT=%s\n", profile, hr)
			ok = ok && !hr.failed()
		} else {
			fmt.Fprintf(w, "    MF_MT_MPEG2_PROFILE omitted for general_profile_idc=%d\n", profileIDC)
		}
	}
	blob, key, label, encoding := info.HVCC, &mftUserData, "MF_MT_USER_DATA", "hvcC configuration record"
	if format == mftHEVCES {
		blob, key, label, encoding = info.AnnexB, &mftSeqHeader, "MF_MT_MPEG_SEQUENCE_HEADER", "Annex B parameter sets"
	}
	if len(blob) == 0 {
		fmt.Fprintf(w, "    %s omitted (missing %s)\n", label, encoding)
		return input, ok && format == mftHEVCES
	}
	hr = call(input, mftSetBlob, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&blob[0])), uintptr(len(blob)))
	fmt.Fprintf(w, "    SetBlob(%s, %s, %d bytes) HRESULT=%s\n", label, encoding, len(blob), hr)
	return input, ok && !hr.failed()
}

func mftProbeOutput(w io.Writer, transform uintptr) {
	var selected uintptr
	selectedIndex := -1
	for index := 0; index < 4; index++ {
		var out uintptr
		hr := call(transform, mftGetOutputType, 0, uintptr(index), uintptr(unsafe.Pointer(&out)))
		if hr == mftNoMoreTypes {
			fmt.Fprintf(w, "    GetOutputAvailableType(0,%d) HRESULT=%s (MF_E_NO_MORE_TYPES)\n", index, hr)
		} else {
			fmt.Fprintf(w, "    GetOutputAvailableType(0,%d) HRESULT=%s\n", index, hr)
		}
		if hr.failed() {
			continue
		}
		if out == 0 {
			fmt.Fprintln(w, "      GetOutputAvailableType returned a null media type")
			continue
		}
		var outSubtype windows.GUID
		subtypeHR := getGUID(out, &subtype, &outSubtype)
		if subtypeHR.failed() {
			fmt.Fprintf(w, "      GetGUID(MF_MT_SUBTYPE) HRESULT=%s\n", subtypeHR)
		} else {
			fmt.Fprintf(w, "      MF_MT_SUBTYPE=%s HRESULT=%s\n", outSubtype, subtypeHR)
		}
		if selected == 0 {
			selected, selectedIndex = out, index
			continue
		}
		release(out)
	}
	if selected == 0 {
		fmt.Fprintln(w, "    SetOutputType(0) skipped because no media type was returned")
		return
	}
	defer release(selected)
	hr := call(transform, mftSetOutputType, 0, selected, 0)
	fmt.Fprintf(w, "    SetOutputType(0, available type %d) HRESULT=%s\n", selectedIndex, hr)
}
