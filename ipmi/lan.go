// SPDX-License-Identifier: BSD-3-Clause

package ipmi

const (
	// MaxChannel is the highest number a LAN channel may have. The lowest is 1.
	MaxChannel = 11
	// MaxSessions is the most sessions that Get Session Info can count.
	MaxSessions = 63
)

// Parameters of a LAN configuration, by their numbers.
const (
	LANProgress         uint8 = 0
	LANAuthSupport      uint8 = 1
	LANAuthEnables      uint8 = 2
	LANAddress          uint8 = 3
	LANSource           uint8 = 4
	LANMAC              uint8 = 5
	LANMask             uint8 = 6
	LANHeader           uint8 = 7
	LANARPControl       uint8 = 10
	LANARPInterval      uint8 = 11
	LANGateway          uint8 = 12
	LANGatewayMAC       uint8 = 13
	LANBackupGateway    uint8 = 14
	LANBackupGatewayMAC uint8 = 15
	LANCommunity        uint8 = 16
	LANVLAN             uint8 = 20
	LANVLANPriority     uint8 = 21
	LANSuiteCount       uint8 = 22
	LANSuites           uint8 = 23
	LANSuiteLevels      uint8 = 24
	LANBadPasswords     uint8 = 26
)

// What the data of LANSource says of where the address comes from. Zero says nothing.
const (
	LANSourceStatic byte = 1
	LANSourceDHCP   byte = 2
	LANSourceHost   byte = 3 // the BIOS or the system software
	LANSourceOther  byte = 4 // another protocol
)

// maxVLAN is the highest id of a VLAN.
const maxVLAN = 4094

const vlanOn = 0x80

// VLAN is what LANVLAN says: the id of a VLAN, 0 for none, and whether it is on.
type VLAN struct {
	ID uint16
	On bool
}

// ParseVLAN reads the data of LANVLAN. It refuses with ErrMalformed an id past 4094, reserved bits, and none that is on.
func ParseVLAN(data []byte) (VLAN, error) {
	if len(data) != 2 {
		return VLAN{}, ErrMalformed
	}
	v := VLAN{ID: uint16(data[0]) | uint16(data[1]&0x0f)<<8, On: data[1]&vlanOn != 0}
	if data[1]&0x70 != 0 || v.ID > maxVLAN || v.On && v.ID == 0 {
		return VLAN{}, ErrMalformed
	}
	return v, nil
}

// MarshalBinary is the data of LANVLAN, refused with ErrValue for an id past 4094.
func (v VLAN) MarshalBinary() ([]byte, error) {
	if v.ID > maxVLAN {
		return nil, ErrValue
	}
	data := []byte{byte(v.ID & 0xff), byte(v.ID >> 8)}
	if v.On {
		data[1] |= vlanOn
	}
	return data, nil
}
