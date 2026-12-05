//go:build linux

package types

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const (
	termICRNL   = 0x100
	termIXON    = 0x400
	termOPOST   = 0x1
	termONLCR   = 0x4
	termOLCUC   = 0x2
	termIGNBRK  = 0x1
	termBRKINT  = 0x2
	termPARMRK  = 0x8
	termISTRIP  = 0x20
	termINLCR   = 0x40
	termIGNCR   = 0x80
	termOCRNL   = 0x8
	termOFILL   = 0x40
	termECHONL  = 0x40
	termECHOCTL = 0x200
	termISIG    = 0x1
	termICANON  = 0x2
	termECHO    = 0x8
	termECHOE   = 0x10
	termECHOK   = 0x20
	termIEXTEN  = 0x8000
)

type ttyCC struct {
	index int
	value uint8
}

var saneCC = []ttyCC{{0, 3}, {1, 28}, {2, 127}, {3, 21}, {4, 4}, {8, 17}, {9, 19}, {10, 26}, {12, 18}, {14, 23}, {15, 22}, {6, 1}}

func openProcessTTY() *os.File {
	f, e := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if e == nil {
		return f
	}
	f, e = os.OpenFile("/proc/self/fd/0", os.O_RDWR, 0)
	if e == nil {
		return f
	}
	return nil
}
func ioctlTermios(fd int, request uintptr, attrs *syscall.Termios) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), request, uintptr(unsafe.Pointer(attrs)))
	if errno != 0 {
		return errno
	}
	return nil
}
func RestartOutput() {
	f := openProcessTTY()
	if f == nil {
		return
	}
	defer f.Close()
	var attrs syscall.Termios
	if ioctlTermios(int(f.Fd()), syscall.TCGETS, &attrs) != nil {
		return
	}
	restored := attrs
	attrs.Iflag &^= termIXON
	if ioctlTermios(int(f.Fd()), syscall.TCSETS, &attrs) == nil {
		_ = ioctlTermios(int(f.Fd()), syscall.TCSETS, &restored)
	}
}
func EnsureCookedTty() TtyCooked {
	f := openProcessTTY()
	if f == nil {
		return TtyCookedUnavailable
	}
	defer f.Close()
	var attrs syscall.Termios
	if ioctlTermios(int(f.Fd()), syscall.TCGETS, &attrs) != nil {
		return TtyCookedUnavailable
	}
	if attrs.Lflag&(termICANON|termECHO) == termICANON|termECHO {
		return TtyCookedAlreadyCooked
	}
	attrs.Iflag &^= termIGNBRK | termBRKINT | termPARMRK | termISTRIP | termINLCR | termIGNCR
	attrs.Iflag |= termICRNL | termIXON
	attrs.Oflag &^= termOCRNL | termOLCUC | termOFILL
	attrs.Oflag |= termOPOST | termONLCR
	attrs.Lflag &^= termECHONL | termECHOCTL
	attrs.Lflag |= termISIG | termICANON | termECHO | termECHOE | termECHOK | termIEXTEN
	for _, cc := range saneCC {
		attrs.Cc[cc.index] = cc.value
	}
	if ioctlTermios(int(f.Fd()), syscall.TCSETS, &attrs) != nil {
		_, _ = fmt.Fprint(os.Stderr, "Beehive: a raw terminal could not be repaired.\n")
		return TtyCookedUnavailable
	}
	return TtyCookedRepaired
}
