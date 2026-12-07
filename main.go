//go:build windows

package main

import (
	"context"
	"encoding/binary"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// Windows reports the Lift Left's Bluetooth mouse collection as B031.
// The device name is used only to decide which global button order to apply.
const (
	windowClass  = "LiftClickSwitchWindow"
	wmDestroy    = 0x0002
	wmClose      = 0x0010
	wmInput      = 0x00FF
	wmDevice     = 0x00FE
	wmEndSession = 0x0016

	ridHeader      = 0x10000005
	ridInput       = 0x10000003
	ridiDeviceName = 0x20000007
	ridevInputSink = 0x00000100
	ridevDevNotify = 0x00002000
	smSwapButton   = 23
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	registerClass    = user32.NewProc("RegisterClassExW")
	createWindow     = user32.NewProc("CreateWindowExW")
	findWindow       = user32.NewProc("FindWindowW")
	defWindowProc    = user32.NewProc("DefWindowProcW")
	registerRawInput = user32.NewProc("RegisterRawInputDevices")
	getRawInputData  = user32.NewProc("GetRawInputData")
	getDeviceInfo    = user32.NewProc("GetRawInputDeviceInfoW")
	getCursorPos     = user32.NewProc("GetCursorPos")
	swapMouseButton  = user32.NewProc("SwapMouseButton")
	getSystemMetrics = user32.NewProc("GetSystemMetrics")
	getMessage       = user32.NewProc("GetMessageW")
	translateMessage = user32.NewProc("TranslateMessage")
	dispatchMessage  = user32.NewProc("DispatchMessageW")
	destroyWindow    = user32.NewProc("DestroyWindow")
	postQuitMessage  = user32.NewProc("PostQuitMessage")
	sendMessage      = user32.NewProc("SendMessageW")
	getModuleHandle  = kernel32.NewProc("GetModuleHandleW")

	knownDevices  = make(map[uintptr]bool)
	lastLiftNanos atomic.Int64
	swapMu        sync.Mutex
)

type point struct{ X, Y int32 }

type message struct {
	Window  uintptr
	Message uint32
	_       uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Point   point
	Private uint32
}

type windowClassEx struct {
	Size        uint32
	Style       uint32
	WindowProc  uintptr
	ClassExtra  int32
	WindowExtra int32
	Instance    uintptr
	Icon        uintptr
	Cursor      uintptr
	Background  uintptr
	MenuName    *uint16
	ClassName   *uint16
	SmallIcon   uintptr
}

type rawInputDevice struct {
	UsagePage uint16
	Usage     uint16
	Flags     uint32
	Target    uintptr
}

type rawInputHeader struct {
	Type   uint32
	Size   uint32
	Device uintptr
	WParam uintptr
}

func main() {
	// Window creation and its message loop must run on the same OS thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	className := syscall.StringToUTF16Ptr(windowClass)
	existing, _, _ := findWindow.Call(uintptr(unsafe.Pointer(className)), 0)
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--stop", "--reset":
			if existing != 0 {
				sendMessage.Call(existing, wmClose, 0, 0)
			}
			setSwap(false)
			return
		}
	}
	if existing != 0 {
		return
	}

	instance, _, _ := getModuleHandle.Call(0)
	class := windowClassEx{
		Size:       uint32(unsafe.Sizeof(windowClassEx{})),
		WindowProc: syscall.NewCallback(windowProc),
		Instance:   instance,
		ClassName:  className,
	}
	if atom, _, _ := registerClass.Call(uintptr(unsafe.Pointer(&class))); atom == 0 {
		return
	}
	window, _, _ := createWindow.Call(
		0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(className)),
		0, 0, 0, 0, 0, 0, 0, instance, 0,
	)
	if window == 0 {
		return
	}

	device := rawInputDevice{UsagePage: 1, Usage: 2, Flags: ridevInputSink | ridevDevNotify, Target: window}
	if ok, _, _ := registerRawInput.Call(uintptr(unsafe.Pointer(&device)), 1, unsafe.Sizeof(device)); ok == 0 {
		destroyWindow.Call(window)
		return
	}
	// The laptop is the normal profile until a Lift input arrives.
	setSwap(false)
	ctx, cancel := context.WithCancel(context.Background())
	var watcher sync.WaitGroup
	watcher.Add(1)
	go func() {
		defer watcher.Done()
		watchPointer(ctx)
	}()
	defer func() {
		cancel()
		watcher.Wait()
		setSwap(false)
	}()

	var msg message
	for {
		status, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if status == 0 || status == ^uintptr(0) {
			return
		}
		translateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		dispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func windowProc(window, event, wParam, lParam uintptr) uintptr {
	switch event {
	case wmInput:
		var header rawInputHeader
		size := uint32(unsafe.Sizeof(header))
		read, _, _ := getRawInputData.Call(lParam, ridHeader,
			uintptr(unsafe.Pointer(&header)), uintptr(unsafe.Pointer(&size)), unsafe.Sizeof(header))
		if read == unsafe.Sizeof(header) {
			lift := isLift(header.Device)
			if !lift {
				setSwap(false)
			} else if liftActivity(lParam, header.Size) {
				lastLiftNanos.Store(time.Now().UnixNano())
				setSwap(true)
			}
		}
	case wmDevice:
		delete(knownDevices, lParam)
	case wmEndSession:
		if wParam != 0 {
			setSwap(false)
		}
	case wmClose:
		setSwap(false)
		destroyWindow.Call(window)
		return 0
	case wmDestroy:
		postQuitMessage.Call(0)
		return 0
	}
	result, _, _ := defWindowProc.Call(window, event, wParam, lParam)
	return result
}

func isLift(device uintptr) bool {
	if device == 0 {
		return false
	} // Precision touchpad and synthetic input.
	if match, ok := knownDevices[device]; ok {
		return match
	}

	var length uint32
	getDeviceInfo.Call(device, ridiDeviceName, 0, uintptr(unsafe.Pointer(&length)))
	if length == 0 {
		return false
	}
	name := make([]uint16, length+1)
	read, _, _ := getDeviceInfo.Call(device, ridiDeviceName,
		uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&length)))
	if read == ^uintptr(0) {
		return false
	}
	upper := strings.ToUpper(syscall.UTF16ToString(name))
	match := strings.Contains(upper, "VID&02046D_PID&B031") ||
		strings.Contains(upper, "VID_046D&PID_B031")
	knownDevices[device] = match
	return match
}

// Ignore idle reports from the Lift. They must not override touchpad input.
func liftActivity(input uintptr, size uint32) bool {
	const mouseInputSize = 48 // 24-byte RAWINPUTHEADER plus 24-byte RAWMOUSE on x64.
	if size < mouseInputSize {
		return true
	}
	data := make([]byte, size)
	readSize := size
	read, _, _ := getRawInputData.Call(input, ridInput,
		uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&readSize)), unsafe.Sizeof(rawInputHeader{}))
	if read == ^uintptr(0) || read < mouseInputSize {
		return true
	}
	buttons := binary.LittleEndian.Uint32(data[28:32])
	x := binary.LittleEndian.Uint32(data[36:40])
	y := binary.LittleEndian.Uint32(data[40:44])
	return buttons != 0 || x != 0 || y != 0
}

func setSwap(swapped bool) {
	swapMu.Lock()
	defer swapMu.Unlock()
	current, _, _ := getSystemMetrics.Call(smSwapButton)
	if (current != 0) == swapped {
		return
	}
	value := uintptr(0)
	if swapped {
		value = 1
	}
	swapMouseButton.Call(value)
}

// Precision touchpads may move the pointer without sending a mouse Raw Input
// message. A cursor move without recent Lift input belongs to another device.
func watchPointer(ctx context.Context) {
	last, ok := cursorPosition()
	if !ok {
		return
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			current, ok := cursorPosition()
			if !ok || current == last {
				continue
			}
			last = current
			if time.Now().UnixNano()-lastLiftNanos.Load() > int64(35*time.Millisecond) {
				setSwap(false)
			}
		}
	}
}

func cursorPosition() (point, bool) {
	var position point
	ok, _, _ := getCursorPos.Call(uintptr(unsafe.Pointer(&position)))
	return position, ok != 0
}
