// SPDX-License-Identifier: BSD-3-Clause

// Package pldm simulates a device on an I2C bus whose firmware an emulated management controller can update. It is a firmware
// device of DMTF's PLDM with one component, reached by MCTP over SMBus, so the controller's own update daemon finds it, asks for
// its versions and gives it an image.
//
// Make a Device, Bind it to a Part, which has the versions and decides what becomes of an image, and serve it at two sockets of
// QEMU. A device i2c-extern is for what the controller writes: give the Device to i2c.Serve. A device i2c-extern-controller is
// for what the Device writes back, as MCTP has it, as a master of the bus: give Run a function that connects to it. Call Changed
// each time that the Part holds something new.
//
// The Device keeps nothing of an image. The Part gets the version that the controller named. Every input
// has a limit. What the Device drops is told to Config.Log once for each cause, in fixed words that quote none of the input.
package pldm
