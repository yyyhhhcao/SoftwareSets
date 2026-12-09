package app

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	procGetProcessMemoryInfo  = windows.NewLazySystemDLL("psapi.dll").NewProc("GetProcessMemoryInfo")
	procGetProcessHandleCount = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessHandleCount")
)

// osVersion is Windows' edition, feature update and build, as 设置 → 系统 →
// 关于 shows them: "Windows 11 24H2 (10.0.26100)".
func osVersion() string {
	v := windows.RtlGetVersion()
	name := "Windows 10"
	if v.BuildNumber >= 22000 { // 11 still answers 10.0
		name = "Windows 11"
	}
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE); err == nil {
		if dv, _, err := k.GetStringValue("DisplayVersion"); err == nil && dv != "" {
			name += " " + dv
		}
		k.Close()
	}
	return fmt.Sprintf("%s (%d.%d.%d)", name, v.MajorVersion, v.MinorVersion, v.BuildNumber)
}

// displayClass is the device class of display adapters; each adapter is a
// numbered subkey holding its driver's description and version.
const displayClass = `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`

// gpuNames lists every display adapter with its driver version: a machine
// with two GPUs plays on either (#27), and a decode failure depends on the
// driver (#52).
func gpuNames() []string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, displayClass, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil
	}
	defer k.Close()
	subs, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return nil
	}
	var names []string
	for _, s := range subs {
		if len(s) != 4 || strings.Trim(s, "0123456789") != "" { // 0000, 0001…; not Properties
			continue
		}
		a, err := registry.OpenKey(k, s, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		desc, _, err := a.GetStringValue("DriverDesc")
		ver, _, _ := a.GetStringValue("DriverVersion")
		a.Close()
		if err != nil || desc == "" || strings.Contains(desc, "Basic Display") || strings.Contains(desc, "Remote Display") {
			continue
		}
		if ver != "" {
			desc += " 驱动 " + ver
		}
		names = append(names, desc)
	}
	return names
}

func processResources() string {
	var parts []string
	h, err := windows.GetCurrentProcess()
	if err == nil {
		type memCountersEx struct {
			CB                         uint32
			PageFaultCount             uint32
			PeakWorkingSetSize         uintptr
			WorkingSetSize             uintptr
			QuotaPeakPagedPoolUsage    uintptr
			QuotaPagedPoolUsage        uintptr
			QuotaPeakNonPagedPoolUsage uintptr
			QuotaNonPagedPoolUsage     uintptr
			PagefileUsage              uintptr
			PeakPagefileUsage          uintptr
			PrivateUsage               uintptr
		}
		var mc memCountersEx
		mc.CB = uint32(unsafe.Sizeof(mc))
		if r, _, _ := procGetProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&mc)), uintptr(mc.CB)); r != 0 {
			parts = append(parts, fmt.Sprintf("私有内存 %.1f MiB", float64(mc.PrivateUsage)/(1<<20)))
		}
		if n := currentProcessThreads(); n > 0 {
			parts = append(parts, fmt.Sprintf("线程 %d", n))
		}
		var handles uint32
		if r, _, _ := procGetProcessHandleCount.Call(uintptr(h), uintptr(unsafe.Pointer(&handles))); r != 0 {
			parts = append(parts, fmt.Sprintf("句柄 %d", handles))
		}
	}
	parts = append(parts, goAndPlayerResources())
	return strings.Join(parts, "，")
}

func currentProcessThreads() int {
	pid := windows.GetCurrentProcessId()
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(snap)
	var te windows.ThreadEntry32
	te.Size = uint32(unsafe.Sizeof(te))
	if err := windows.Thread32First(snap, &te); err != nil {
		return 0
	}
	n := 0
	for {
		if te.OwnerProcessID == pid {
			n++
		}
		te.Size = uint32(unsafe.Sizeof(te))
		if windows.Thread32Next(snap, &te) != nil {
			break
		}
	}
	return n
}
