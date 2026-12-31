// SPDX-License-Identifier: BSD-3-Clause

package ipmi

import "time"

// Revision is a firmware revision as Get Device ID gives it: a major of seven bits, and a minor in BCD.
type Revision struct{ Major, Minor uint8 }

// SensorID names a sensor of a controller.
type SensorID struct{ LUN, Number uint8 }

// Boot options that a chassis may have, by their parameters in Set and Get System Boot Options.
const (
	BootProgress    uint8 = 0 // whether options are being set
	BootClearing    uint8 = 3 // what does not clear the valid bit of the flags
	BootAcknowledge uint8 = 4 // who has handled the boot information
	BootFlagsOption uint8 = 5
)

// IsBootOption says whether the specification defines a parameter of the boot options, or leaves it to a vendor to.
func IsBootOption(parameter uint8) bool { return parameter <= 7 || parameter >= 96 && parameter <= 127 }

// What the parameters of serial over LAN count its times in, and the most of its retries.
const (
	SOLAccumulateUnit = 5 * time.Millisecond
	SOLRetryUnit      = 10 * time.Millisecond
	MaxSOLRetries     = 7
)
