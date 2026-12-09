//go:build windows

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type deviceMode string

const (
	deviceNone       deviceMode = "none"
	deviceHardware10 deviceMode = "11_0"
	deviceHardware11 deviceMode = "11_1"
	deviceWARP       deviceMode = "warp"
)

var (
	createDXGIFactory = windows.NewLazySystemDLL("dxgi.dll").NewProc("CreateDXGIFactory1")
	createD3DDevice   = windows.NewLazySystemDLL("d3d11.dll").NewProc("D3D11CreateDevice")
	createManager     = mfplat.NewProc("MFCreateDXGIDeviceManager")

	iidFactory1    = guid("{770aae78-f26f-4dba-a829-253c83d1b387}")
	iidDXGIDevice  = guid("{54ec77fa-1377-44e6-8c32-88fd5f44c84c}")
	iidMultithread = guid("{9b7e4e00-342c-4106-a19f-4f2704f689f0}")
	iidVideoDevice = guid("{10ec4d5b-975a-4689-b9e4-d0aac30fe333}")
	profileMain    = guid("{5b11d51b-2f4c-4452-bcc3-09f2a1160cc0}")
	profileMain10  = guid("{107af0e0-ef1a-4d19-aba8-67a1a1630d13}")
)

const (
	dxgiNotFound hresult = 0x887a0002
	d3dBGRA              = 0x20
	d3dVideo             = 0x800
)

type nativeError struct {
	operation string
	hr        hresult
}

func (e nativeError) Error() string { return fmt.Sprintf("%s=%s", e.operation, e.hr) }

func nativeHR(err error) hresult {
	var e nativeError
	if errors.As(err, &e) {
		return e.hr
	}
	return 0
}

// DXGI_ADAPTER_DESC1 and DXGI_OUTPUT_DESC, with SIZE_T/HMONITOR native-sized.
type adapterDesc struct {
	Name                                          [128]uint16
	VendorID, DeviceID, SubSysID, Revision        uint32
	DedicatedVideo, DedicatedSystem, SharedSystem uintptr
	LUID                                          windows.LUID
	Flags                                         uint32
}

type outputDesc struct {
	Name                     [32]uint16
	Left, Top, Right, Bottom int32
	Attached, Rotation       uint32
	Monitor                  uintptr
}

type adapter struct {
	ptr      uintptr
	desc     adapterDesc
	descHR   hresult
	primary  bool
	outputHR hresult
}

func enumerateAdapters() ([]adapter, error) {
	if err := createDXGIFactory.Find(); err != nil {
		return nil, err
	}
	var factory uintptr
	r, _, _ := createDXGIFactory.Call(uintptr(unsafe.Pointer(&iidFactory1)), uintptr(unsafe.Pointer(&factory)))
	if hr := hresult(r); hr.failed() {
		return nil, fmt.Errorf("CreateDXGIFactory1=%s", hr)
	}
	defer release(factory)
	var adapters []adapter
	for i := uintptr(0); ; i++ {
		var a adapter
		hr := call(factory, 12, i, uintptr(unsafe.Pointer(&a.ptr))) // IDXGIFactory1.EnumAdapters1
		if hr == dxgiNotFound {
			return adapters, nil
		}
		if hr.failed() {
			return adapters, fmt.Errorf("EnumAdapters1(%d)=%s", i, hr)
		}
		a.descHR = call(a.ptr, 10, uintptr(unsafe.Pointer(&a.desc))) // IDXGIAdapter1.GetDesc1
		a.primary, a.outputHR = hasPrimaryOutput(a.ptr)
		adapters = append(adapters, a)
	}
}

func hasPrimaryOutput(a uintptr) (bool, hresult) {
	var descHR hresult
	for i := uintptr(0); ; i++ {
		var output uintptr
		hr := call(a, 7, i, uintptr(unsafe.Pointer(&output))) // IDXGIAdapter.EnumOutputs
		if hr == dxgiNotFound {
			return false, descHR
		}
		if hr.failed() {
			return false, hr
		}
		var d outputDesc
		hr = call(output, 7, uintptr(unsafe.Pointer(&d))) // IDXGIOutput.GetDesc
		release(output)
		if hr.failed() {
			descHR = hr
			continue
		}
		if d.Attached != 0 && d.Left == 0 && d.Top == 0 {
			return true, 0
		}
	}
}

func releaseAdapters(adapters []adapter) {
	for _, a := range adapters {
		release(a.ptr)
	}
}

func primaryAdapter(adapters []adapter) int {
	for i, a := range adapters {
		if a.primary {
			return i
		}
	}
	return -1
}

func userChoseGPU() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\DirectX\UserGpuPreferences`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	value, _, err := key.GetStringValue(exe)
	return err == nil && (strings.Contains(value, "GpuPreference=1;") || strings.Contains(value, "GpuPreference=2;"))
}

func requestedLevels(mode deviceMode) []uint32 {
	levels := []uint32{0xb000, 0xa100, 0xa000} // 11_0, 10_1, 10_0
	if mode == deviceHardware11 {
		levels = append([]uint32{0xb100}, levels...) // 11_1 first
	}
	return levels
}

func d3dDevice(mode deviceMode, adapter, flags uintptr) (uintptr, uint32, error) {
	if err := createD3DDevice.Find(); err != nil {
		return 0, 0, err
	}
	driver := uintptr(1) // D3D_DRIVER_TYPE_HARDWARE
	if adapter != 0 {
		driver = 0 // D3D_DRIVER_TYPE_UNKNOWN with explicit adapter
	} else if mode == deviceWARP {
		driver = 5 // D3D_DRIVER_TYPE_WARP
	}
	levels := requestedLevels(mode)
	var dev uintptr
	var level uint32
	r, _, _ := createD3DDevice.Call(adapter, driver, 0, flags,
		uintptr(unsafe.Pointer(&levels[0])), uintptr(len(levels)), 7,
		uintptr(unsafe.Pointer(&dev)), uintptr(unsafe.Pointer(&level)), 0)
	if hr := hresult(r); hr.failed() {
		release(dev)
		return 0, 0, nativeError{fmt.Sprintf("D3D11CreateDevice(%s, flags=0x%x)", mode, flags), hr}
	}
	return dev, level, nil
}

// mygo tries the primary display adapter first, then lets Windows choose.
// WARP is requested independently so a hardware failure stays visible.
func playbackDevice(mode deviceMode) (uintptr, uint32, error) {
	if mode == deviceWARP {
		// WARP supplies software D3D surfaces. It can reject VIDEO_SUPPORT
		// even when it can back a DXGI manager for a software decoder.
		return d3dDevice(mode, 0, d3dBGRA)
	}
	if !userChoseGPU() {
		adapters, _ := enumerateAdapters()
		defer releaseAdapters(adapters)
		if i := primaryAdapter(adapters); i >= 0 {
			dev, level, err := d3dDevice(mode, adapters[i].ptr, d3dBGRA|d3dVideo)
			if err == nil {
				return dev, level, nil
			}
			dev, level, fallback := d3dDevice(mode, 0, d3dBGRA|d3dVideo)
			if fallback != nil {
				return 0, 0, fmt.Errorf("primary: %v; Windows default: %w", err, fallback)
			}
			return dev, level, nil
		}
	}
	return d3dDevice(mode, 0, d3dBGRA|d3dVideo)
}

func deviceAdapter(dev uintptr) (adapterDesc, hresult) {
	var desc adapterDesc
	dxgi, hr := query(dev, &iidDXGIDevice)
	if hr.failed() {
		return desc, hr
	}
	defer release(dxgi)
	var a uintptr
	if hr = call(dxgi, 7, uintptr(unsafe.Pointer(&a))); hr.failed() { // IDXGIDevice.GetAdapter
		return desc, hr
	}
	defer release(a)
	hr = call(a, 8, uintptr(unsafe.Pointer(&desc))) // IDXGIAdapter.GetDesc (prefix of Desc1)
	return desc, hr
}

func videoProfiles(dev uintptr) (main, main10 bool, result hresult) {
	v, hr := query(dev, &iidVideoDevice)
	if hr.failed() {
		return false, false, hr
	}
	defer release(v)
	count := uintptr(call(v, 11)) // ID3D11VideoDevice.GetVideoDecoderProfileCount
	for i := uintptr(0); i < count; i++ {
		var p windows.GUID
		hr := call(v, 12, i, uintptr(unsafe.Pointer(&p))) // GetVideoDecoderProfile
		if hr.failed() {
			result = hr
			continue
		}
		main = main || p == profileMain
		main10 = main10 || p == profileMain10
	}
	return main, main10, result
}

func makeManager(dev uintptr) (uintptr, error) {
	if err := createManager.Find(); err != nil {
		return 0, err
	}
	if mt, hr := query(dev, &iidMultithread); !hr.failed() {
		call(mt, 5, 1) // ID3D10Multithread.SetMultithreadProtected(TRUE)
		release(mt)
	}
	var token uint32
	var manager uintptr
	r, _, _ := createManager.Call(uintptr(unsafe.Pointer(&token)), uintptr(unsafe.Pointer(&manager)))
	if hr := hresult(r); hr.failed() {
		return 0, nativeError{"MFCreateDXGIDeviceManager", hr}
	}
	if hr := call(manager, 7, dev, uintptr(token)); hr.failed() { // IMFDXGIDeviceManager.ResetDevice
		release(manager)
		return 0, nativeError{"IMFDXGIDeviceManager.ResetDevice", hr}
	}
	return manager, nil
}

func newDXGIManager(mode deviceMode) (uintptr, func(), error) {
	dev, _, err := playbackDevice(mode)
	if err != nil {
		return 0, nil, err
	}
	manager, err := makeManager(dev)
	if err != nil {
		release(dev)
		return 0, nil, err
	}
	return manager, func() { release(manager); release(dev) }, nil
}

func printAdapters(w io.Writer) {
	adapters, err := enumerateAdapters()
	defer releaseAdapters(adapters)
	if err != nil {
		fmt.Fprintf(w, "DXGI enumeration: %v\n", err)
	}
	primary := primaryAdapter(adapters)
	explicit := !userChoseGPU()
	for i, a := range adapters {
		fmt.Fprintf(w, "adapter[%d] %q vendor=0x%04x device=0x%04x VRAM=%d bytes primary=%t mygoFirstChoice=%t GetDesc1=%s outputs=%s\n",
			i, windows.UTF16ToString(a.desc.Name[:]), a.desc.VendorID, a.desc.DeviceID, a.desc.DedicatedVideo,
			a.primary, explicit && i == primary, a.descHR, a.outputHR)
	}
	if !explicit || primary == -1 {
		fmt.Fprintf(w, "mygo first choice: Windows default (GPU preference for this executable=%t)\n", !explicit)
	}
	var a uintptr
	if primary >= 0 {
		a = adapters[primary].ptr
	}
	for _, mode := range []deviceMode{deviceHardware11, deviceHardware10} {
		dev, level, err := d3dDevice(mode, a, d3dBGRA|d3dVideo)
		if err != nil {
			fmt.Fprintln(w, err)
			continue
		}
		main, main10, profilesHR := videoProfiles(dev)
		desc, descHR := deviceAdapter(dev)
		fmt.Fprintf(w, "D3D11 requested=%#x chosenFeatureLevel=0x%04x adapter=%q adapterHR=%s HEVCMain=%t HEVCMain10=%t profilesHR=%s\n",
			requestedLevels(mode), level, windows.UTF16ToString(desc.Name[:]), descHR, main, main10, profilesHR)
		release(dev)
	}
}
