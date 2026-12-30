// SPDX-License-Identifier: BSD-3-Clause

// Package i2c simulates devices on the I2C buses of a management controller that a QEMU emulates, so that the controller's
// firmware finds the sensors, EEPROMs and other parts of a real board.
//
// To add a part, make one with NewSensor, NewEEPROM, NewRegisters, NewClock or NewPMBus, or write your own Device. Then connect
// to the socket of QEMU's device for it, and call Serve. Set the values that the part shows at any time, and use SetSilent
// for a part that is not there.
//
// A Controller does the opposite: it reads and writes a bus itself, as a second master such as a server or a card does.
//
// QEMU itself does not have the devices that this needs, i2c-extern for each part and i2c-extern-controller for a Controller.
// They are in the builds of github.com/sineferro/qemu-build. QEMU stops the whole machine while it waits for a part's answer,
// so every part answers at once from what it holds.
//
// QEMU listens on a unix socket for each device. A request is two bytes, a step and a value. Most are answered by one byte:
//
//	W  start to write      0 if the part accepts, 1 if it refuses
//	R  start to read       the same
//	w  write the value     the same
//	r  read                the byte
//	n  end of the reading  no answer
//	p  stop                no answer
//
// With W and R, a Controller sends the 7-bit address as the value. A part ignores the value there.
package i2c
