//go:build windows

package teleport

import (
	"context"
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procGetExtendedTcpTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

const tcpTableOwnerPidListener = 3 // TCP_TABLE_OWNER_PID_LISTENER

// tcpRowOwnerPid is MIB_TCPROW_OWNER_PID; address and port are in network order.
type tcpRowOwnerPid struct {
	State, LocalAddr, LocalPort, RemoteAddr, RemotePort, OwningPid uint32
}

// tcpListeners reads the IPv4 listening sockets with their owner processes.
func tcpListeners() ([]listener, error) {
	size := uint32(16 << 10)
	for try := 0; try < 5; try++ {
		buf := make([]uint32, size/4+1)
		size = uint32(len(buf) * 4)
		r, _, _ := procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)),
			0, uintptr(windows.AF_INET), tcpTableOwnerPidListener, 0)
		if windows.Errno(r) == windows.ERROR_INSUFFICIENT_BUFFER {
			continue
		}
		if r != 0 {
			return nil, fmt.Errorf("GetExtendedTcpTable: %w", windows.Errno(r))
		}
		// DWORD dwNumEntries, then the rows.
		rows := unsafe.Slice((*tcpRowOwnerPid)(unsafe.Pointer(&buf[1])), int(buf[0]))
		out := make([]listener, 0, len(rows))
		for _, row := range rows {
			out = append(out, listener{
				addr: *(*[4]byte)(unsafe.Pointer(&row.LocalAddr)),
				port: int(row.LocalPort&0xff)<<8 | int(row.LocalPort>>8&0xff),
				pid:  int(row.OwningPid),
			})
		}
		return out, nil
	}
	return nil, errors.New("GetExtendedTcpTable: the table kept growing")
}

// probeApp is ready when pid alone listens on 127.0.0.1:port and the health
// request through it answers 200.
func probeApp(ctx context.Context, port, pid int) error {
	rows, err := tcpListeners()
	if err != nil {
		return err
	}
	if !listenerOwnedBy(rows, port, pid) {
		return errors.New("the tunnel's listener is not tsh's")
	}
	return healthOK(ctx, port)
}
