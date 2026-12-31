// SPDX-License-Identifier: BSD-3-Clause

package tool

import (
	"encoding/binary"
	"fmt"

	"github.com/sineferro/libhootl/firmware/fdt"
)

// MaxTree is the largest device tree that is read. One that holds a kernel and a file system is large.
const MaxTree = 1 << 30

// Tree returns the device tree that begins at that place, and its bytes, which a change of the tree changes.
func (i *Image) Tree(at int64) (*fdt.Tree, []byte, error) {
	none := fmt.Errorf("%s: there is no whole device tree at %d", i.Name(), at)
	head, err := i.Bytes(at, 8, 8)
	if err != nil {
		return nil, nil, err
	}
	size := int64(binary.BigEndian.Uint32(head[4:]))
	if at+size > i.Size || size == 0 {
		return nil, nil, none
	}
	b, err := i.Bytes(at, size, MaxTree)
	if err != nil {
		return nil, nil, err
	}
	tree, err := fdt.Parse(b)
	if err != nil {
		return nil, nil, none
	}
	return tree, b, nil
}
