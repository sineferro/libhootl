// SPDX-License-Identifier: BSD-3-Clause

package configspace

// Field is one entry of the vital product data, such as the part number, whose Key is PN.
type Field struct{ Key, Value string }

const (
	checksumKey = "RV"
	maxVPD      = 1 << 15 // The register for the address has 15 bits.
)

// VPD returns the encoded vital product data of a product with a name and read-only fields. A key has exactly 2 bytes, and a
// value at most 255. VPD adds the field RV itself, which holds the checksum. All of the data has at most 32 KiB. VPD panics if
// the name or the fields break one of these rules.
func VPD(name string, fields []Field) []byte {
	const nameTag, readTag, endTag = 0x82, 0x90, 0x78
	resource := func(out []byte, tag byte, data []byte) []byte {
		return append(append(out, tag, byte(len(data)), byte(len(data)>>8)), data...)
	}
	b := resource(nil, nameTag, []byte(name))
	var read []byte
	for i, f := range fields {
		if len(f.Key) != 2 || f.Key == checksumKey {
			refuse("field %d of the VPD: a key has 2 bytes and is not %s", i, checksumKey)
		}
		if len(f.Value) > 255 {
			refuse("field %d of the VPD has a value of %d bytes: at most 255 fit", i, len(f.Value))
		}
		read = append(append(read, f.Key[0], f.Key[1], byte(len(f.Value))), f.Value...)
	}
	// Some tools fail if the length is not a multiple of 4. The checksum field takes the padding.
	const headers, checksumField = 3 + 3, 4
	if most := headers + len(name) + len(read) + checksumField + 3 + 1; most > maxVPD {
		refuse("the VPD is too long: at most %d bytes fit", maxVPD)
	}
	spare := -(headers + len(name) + len(read) + checksumField + 1) & 3
	read = append(append(read, checksumKey...), byte(1+spare), 0)
	checksum := headers + len(name) + len(read) - 1
	b = resource(b, readTag, append(read, make([]byte, spare)...))
	sum := byte(0)
	for _, v := range b {
		sum += v
	}
	b[checksum] = -sum
	return append(b, endTag)
}
