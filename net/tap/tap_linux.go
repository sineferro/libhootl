// SPDX-License-Identifier: BSD-3-Clause

package tap

import (
	"errors"
	"fmt"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

// Open takes the tap named, which has to be there, be up and be this user's. Each Read of the file is one frame that was sent
// out of the interface, and each Write one frame that arrives at it. The interface has a carrier while the file is open.
func Open(name string) (*os.File, error) {
	tap, err := find(name)
	if err != nil {
		return nil, err
	}
	// With the right to it the kernel would attach to a tap that is down, and no frame would pass.
	if tap.Flags&net.FlagUp == 0 {
		return nil, &refusal{fmt.Sprintf("the tap %s is down", name), []error{ErrDown}}
	}
	return attach(name)
}

// Check reports whether the tap named can be had by a program that opens it itself, such as QEMU. It takes the tap and lets it
// go again. The tap may be down, as it may be brought up later.
func Check(name string) error {
	if _, err := find(name); err != nil {
		return err
	}
	f, err := attach(name)
	if err != nil {
		return err
	}
	return f.Close()
}

// find is asked first: with the right to it the kernel would make a tap that is not there, which nothing leads to.
func find(name string) (*net.Interface, error) {
	tap, err := net.InterfaceByName(name)
	if err != nil {
		return nil, &refusal{fmt.Sprintf("there is no tap %s", name), []error{ErrNone}}
	}
	return tap, nil
}

func attach(name string) (*os.File, error) {
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, &refusal{fmt.Sprintf("/dev/net/tun: %v", err), []error{ErrOther, err}}
	}
	request, err := unix.NewIfreq(name)
	if err == nil {
		request.SetUint16(unix.IFF_TAP | unix.IFF_NO_PI)
		err = unix.IoctlIfreq(fd, unix.TUNSETIFF, request)
	}
	if err == nil {
		return os.NewFile(uintptr(fd), name), nil //nolint:gosec // it is no negative number
	}
	unix.Close(fd) //nolint:errcheck // nothing was written
	return nil, refused(name, err)
}

// refused is why the kernel did not attach to the interface named.
func refused(name string, err error) error {
	switch {
	case errors.Is(err, unix.EBUSY):
		return &refusal{fmt.Sprintf("another process has the tap %s: stop it, or give another tap", name), []error{ErrBusy, err}}
	case errors.Is(err, unix.EPERM):
		return &refusal{fmt.Sprintf("the tap %s is not this user's", name), []error{ErrOther, err}}
	}
	return &refusal{fmt.Sprintf("%s is no tap of one queue: %v", name, err), []error{ErrOther, err}}
}
